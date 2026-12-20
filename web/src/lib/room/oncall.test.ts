import { expect, it } from 'vitest';
import type { OnCall } from '#lib/api/index.ts';
import { whoHears } from './oncall.ts';

const person = (userId: string, extra = {}) => ({
	userId,
	channels: 1,
	inHours: true,
	nextHours: null,
	viaRotaId: null,
	...extra
});
const onCall = (steps: ReturnType<typeof person>[][], heldUntil: string | null = null) =>
	({
		rotas: [],
		overrides: [],
		policies: [{ id: 'p', isDefault: true, repeat: 2, steps: steps.map(() => ({ targets: [], waitMinutes: 10 })) }],
		now: [{ policyId: 'p', heldUntil, steps: steps.map((people) => ({ people })) }]
	}) as unknown as OnCall;
const name = (id: string) => id;

it('names people in the order they hear of it, each once', () => {
	expect(whoHears(onCall([[person('Tom')], [person('Priya'), person('Tom')], [person('Jonah')]]), name, false)).toBe(
		'Pages Tom straight away, then Priya after 10 minutes and Jonah after 20 minutes, until someone acknowledges.'
	);
});

it('leaves out people who are off, unless it is urgent', () => {
	const now = onCall([[person('Tom', { inHours: false })], [person('Priya')]]);
	expect(whoHears(now, name, false)).toBe('Pages Priya straight away, until someone acknowledges.');
	expect(whoHears(now, name, true)).toBe('Pages Tom straight away, then Priya after 10 minutes, until someone acknowledges.');
});

it('says when it waits, and when nobody can be reached', () => {
	expect(whoHears(onCall([[person('Tom', { inHours: false })]], '2026-12-20T09:00:00Z'), name, false)).toMatch(/waits until/);
	expect(whoHears(onCall([[person('Tom', { channels: 0 })]]), name, true)).toMatch(/no one/);
});
