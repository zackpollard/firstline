import { describe, expect, it } from 'vitest';
import { dayBars, dayList, hoursAt, hoursInWords, overnight } from './hours.ts';

const working = [
	{ days: [1, 2, 3, 4, 5], start: '09:00', end: '22:00' },
	{ days: [0, 6], start: '10:00', end: '23:00' }
];
const at = (text: string) => Date.parse(text);

describe('hours', () => {
	it('are always open without windows', () => {
		expect(hoursAt([], 'Europe/London', at('2026-12-20T03:00Z'))).toEqual({ open: true, changes: null });
	});

	it('say when they end, and when they start again', () => {
		// Sunday 20 December 2026.
		expect(hoursAt(working, 'Europe/London', at('2026-12-20T12:00Z'))).toEqual({ open: true, changes: at('2026-12-20T23:00Z') });
		expect(hoursAt(working, 'Europe/London', at('2026-12-20T23:00Z'))).toEqual({ open: false, changes: at('2026-12-21T09:00Z') });
		expect(hoursAt(working, 'America/New_York', at('2026-12-20T12:00Z'))).toEqual({
			open: false,
			changes: at('2026-12-20T15:00Z')
		});
	});

	it('run past midnight, and join up with what follows', () => {
		const night = [{ days: [5], start: '20:00', end: '02:00' }];
		expect(hoursAt(night, 'UTC', at('2026-12-26T01:00Z'))).toEqual({ open: true, changes: at('2026-12-26T02:00Z') });
		expect(overnight(night[0]!)).toBe(true);
		const joined = [...night, { days: [6], start: '02:00', end: '08:00' }];
		expect(hoursAt(joined, 'UTC', at('2026-12-26T01:00Z'))).toEqual({ open: true, changes: at('2026-12-26T08:00Z') });
		const always = [{ days: [0, 1, 2, 3, 4, 5, 6], start: '00:00', end: '24:00' }];
		expect(hoursAt(always, 'UTC', at('2026-12-26T01:00Z'))).toEqual({ open: true, changes: null });
	});

	it('start at the same local time after the clocks change', () => {
		// The clocks in London went forward on Sunday 28 March 2027.
		const mornings = [{ days: [0], start: '09:00', end: '10:00' }];
		expect(hoursAt(mornings, 'Europe/London', at('2027-03-27T12:00Z')).changes).toBe(at('2027-03-28T08:00Z'));
	});

	it('don’t open for a stretch that falls into the hour the clocks skip', () => {
		const skipped = [{ days: [0], start: '01:10', end: '01:40' }];
		expect(hoursAt(skipped, 'Europe/London', at('2027-03-27T12:00Z'))).toEqual({ open: false, changes: at('2027-04-04T00:10Z') });
	});

	it('are drawn per day, with the end of the night before', () => {
		const night = [{ days: [5], start: '18:00', end: '06:00' }];
		expect(dayBars(night, 5)).toEqual([{ from: 0.75, to: 1 }]);
		expect(dayBars(night, 6)).toEqual([{ from: 0, to: 0.25 }]);
		expect(dayBars(night, 0)).toEqual([]);
		expect(dayBars([], 0)).toEqual([{ from: 0, to: 1 }]);
		expect(
			dayBars(
				[
					{ days: [1], start: '09:00', end: '12:00' },
					{ days: [1], start: '11:00', end: '18:00' }
				],
				1
			)
		).toEqual([{ from: 0.375, to: 0.75 }]);
	});

	it('read like something a person would say', () => {
		expect(hoursInWords(working)).toBe('Mon to Fri 09:00–22:00, Sat and Sun 10:00–23:00');
		expect(hoursInWords([{ days: [5, 6], start: '20:00', end: '02:00' }])).toBe('Fri and Sat 20:00–02:00 the next day');
		expect(hoursInWords([{ days: [0, 1, 2, 3, 4, 5, 6], start: '07:00', end: '24:00' }])).toBe('Every day 07:00–midnight');
		expect(hoursInWords([])).toBe('Any time, day or night');
		expect(dayList([1, 3, 4, 5, 0])).toBe('Mon, Wed to Fri and Sun');
	});
});
