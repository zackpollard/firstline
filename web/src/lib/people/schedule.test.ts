import { describe, expect, it } from 'vitest';
import { nextTurn, shiftLength, shiftStart, turnAt, turns, weeks } from './schedule.ts';
import { DAY, fromZonedInput, instantOf, toZonedInput, wallOf } from './zoned.ts';

const at = (text: string) => Date.parse(text);
const rota = {
	...{ id: 'rot_1', timezone: 'Europe/London', startsAt: '2026-12-07T09:00:00Z', shiftDays: 7 },
	members: ['ada', 'grace', 'linus']
};
const cover = (id: string, userId: string, startsAt: string, endsAt: string) => ({
	...{ id, rotaId: 'rot_1', userId, startsAt, endsAt, createdAt: startsAt }
});

describe('wall-clock time', () => {
	it('survives the hour that happens twice and the one that is skipped', () => {
		const zone = 'Europe/London';
		// 01:30 on 25 October 2026 happens twice; the first is still summer time.
		expect(instantOf(Date.UTC(2026, 9, 25, 1, 30), zone)).toBe(at('2026-10-25T00:30Z'));
		// 01:30 on 28 March 2027 never happens, so it's the moment the clock jumps.
		expect(instantOf(Date.UTC(2027, 2, 28, 1, 30), zone)).toBe(at('2027-03-28T01:00Z'));
		expect(wallOf(at('2026-07-01T12:00Z'), zone)).toBe(Date.UTC(2026, 6, 1, 13));
	});

	it('goes into an input and comes back, whatever zone the browser is in', () => {
		expect(toZonedInput('2026-07-01T12:00:00Z', 'America/New_York')).toBe('2026-07-01T08:00');
		expect(fromZonedInput('2026-07-01T08:00', 'America/New_York')).toBe('2026-07-01T12:00:00.000Z');
		expect(fromZonedInput('', 'UTC')).toBeUndefined();
	});
});

describe('a rota', () => {
	it('passes from one person to the next, and starts over', () => {
		const found = turns(rota, [], at('2026-12-08T00:00Z'), at('2027-01-05T00:00Z'));
		expect(found.map((t) => t.userId)).toEqual(['ada', 'grace', 'linus', 'ada', 'grace']);
		expect(found[1]).toMatchObject({ from: at('2026-12-14T09:00Z'), to: at('2026-12-21T09:00Z'), insteadOf: null });
	});

	it('changes over at the same local time in summer', () => {
		expect(shiftStart(rota, 16)).toBe(at('2027-03-29T08:00Z'));
		expect(turnAt(rota, [], at('2027-03-29T08:00Z'))?.userId).toBe('grace');
		expect(turnAt(rota, [], at('2027-03-29T07:59Z'))?.userId).toBe('ada');
	});

	it('has nobody before its first shift', () => {
		const found = turns(rota, [], at('2026-12-06T00:00Z'), at('2026-12-08T00:00Z'));
		expect(found.map((t) => [t.userId, t.from])).toEqual([
			[null, at('2026-12-06T00:00Z')],
			['ada', at('2026-12-07T09:00Z')]
		]);
	});

	it('gives way to cover, and the cover that started last wins', () => {
		const covers = [
			cover('a', 'cover-1', '2026-12-09T00:00:00Z', '2026-12-12T00:00:00Z'),
			cover('b', 'cover-2', '2026-12-10T00:00:00Z', '2026-12-11T00:00:00Z')
		];
		const found = turns(rota, covers, at('2026-12-07T09:00Z'), at('2026-12-14T09:00Z'));
		expect(found.map((t) => t.userId)).toEqual(['ada', 'cover-1', 'cover-2', 'cover-1', 'ada']);
		expect(found[1]).toMatchObject({ insteadOf: 'ada', cover: { id: 'a' } });
	});

	it('finds when it is someone’s turn next', () => {
		expect(nextTurn(rota, [], 'linus', at('2026-12-08T00:00Z'))?.from).toBe(at('2026-12-21T09:00Z'));
		expect(nextTurn(rota, [], 'ada', at('2026-12-08T00:00Z'))?.from).toBe(at('2026-12-08T00:00Z'));
		expect(nextTurn(rota, [], 'someone else', at('2026-12-08T00:00Z'))).toBeUndefined();
	});

	it('finds a turn behind cover, in cover from someone who isn’t on the rota, and in a rota that hasn’t begun', () => {
		const now = at('2026-12-08T00:00Z');
		const away = cover('a', 'cover-1', '2026-12-13T00:00:00Z', '2026-12-22T00:00:00Z');
		expect(nextTurn(rota, [away], 'grace', now)?.from).toBe(at('2027-01-04T09:00Z'));
		const late = cover('b', 'cover-2', '2027-09-01T00:00:00Z', '2027-09-02T00:00:00Z');
		expect(nextTurn(rota, [late], 'cover-2', now)?.from).toBe(at('2027-09-01T00:00Z'));
		const long = cover('c', 'cover-1', '2026-12-07T09:00:00Z', '2027-01-18T09:00:00Z');
		expect(nextTurn(rota, [long], 'grace', now)?.from).toBe(at('2027-01-25T09:00Z'));
		const next = { ...rota, startsAt: '2027-06-07T08:00:00Z' };
		expect(nextTurn(next, [], 'linus', now)?.from).toBe(at('2027-06-21T08:00Z'));
	});

	it('lays weeks out from Monday to Sunday, without gaps', () => {
		const [first, second] = weeks(rota, [], at('2026-12-09T15:00Z'), 2);
		expect(first!.wall).toBe(Date.UTC(2026, 11, 7));
		expect(first!.parts.map((p) => [p.userId, p.before, p.after])).toEqual([
			[null, false, false],
			['ada', false, true]
		]);
		expect(second!.parts.map((p) => p.userId)).toEqual(['ada', 'grace']);
		for (const week of weeks(rota, [], at('2027-03-25T00:00Z'), 3))
			expect(week.parts.reduce((sum, part) => sum + part.width, 0)).toBeCloseTo(1);
	});

	it('leaves every turn something to press, also when both halves are narrow', () => {
		const handles = (shape: typeof rota) =>
			weeks(shape, [], at('2026-12-09T15:00Z'), 3).flatMap((week) => week.parts.filter((part) => part.handle).map((p) => p.from));
		// Turns of a day that change at nine, so that one goes over midnight from Sunday to Monday.
		const daily = { ...rota, shiftDays: 1 };
		const all = new Set(weeks(daily, [], at('2026-12-09T15:00Z'), 3).flatMap((week) => week.parts.map((part) => part.from)));
		expect(new Set(handles(daily))).toEqual(all);
		// A week's turn ends in a sliver on Monday morning, and only the rest of it is a button.
		expect(new Set(handles(rota)).size).toBe(handles(rota).length);
	});

	it('copes with nobody on it', () => {
		expect(turns({ ...rota, members: [] }, [], at('2026-12-08T00:00Z'), at('2026-12-08T00:00Z') + DAY)).toMatchObject([
			{ userId: null }
		]);
	});

	it('says how often it changes', () => {
		expect([1, 7, 14, 3].map(shiftLength)).toEqual(['every day', 'every week', 'every 2 weeks', 'every 3 days']);
	});
});
