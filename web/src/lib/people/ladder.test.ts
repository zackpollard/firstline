import { describe, expect, it } from 'vitest';
import { fallback, inUse, ladder } from './ladder.ts';

const person = (userId: string, inHours: boolean, channels = 1) => ({
	...{ userId, inHours, channels, viaRotaId: null, nextHours: inHours ? null : '2026-12-21T09:00:00Z' }
});
const policy = {
	...{ ...fallback, id: 'esc_1', isDefault: true },
	steps: [10, 10, 15].map((waitMinutes) => ({ waitMinutes, targets: [] }))
};
const now = {
	...{ policyId: 'esc_1', heldUntil: null },
	steps: [
		{ people: [person('linus', false)] },
		{ people: [person('grace', true), person('no-channels', true, 0)] },
		{ people: [person('ada', true)] }
	]
};

describe('a page going through its steps', () => {
	it('passes over a step that tells nobody, without waiting', () => {
		const rungs = ladder(policy, now, false);
		expect(rungs.map((r) => r.after)).toEqual([null, 0, 10]);
		expect(rungs.flatMap((r) => r.people.map((p) => p.state))).toEqual(['off-hours', 'paged', 'unreachable', 'paged']);
	});

	it('ignores hours when it’s urgent', () => {
		expect(ladder(policy, now, true).map((r) => r.after)).toEqual([0, 10, 20]);
	});

	it('uses the default policy, or every admin when there is none', () => {
		const other = { ...policy, id: 'esc_2', isDefault: false };
		expect(inUse({ rotas: [], overrides: [], policies: [other, policy], now: [now] })).toEqual({ policy, now });
		const everyone = { ...now, policyId: '' };
		expect(inUse({ rotas: [], overrides: [], policies: [other], now: [everyone] })).toEqual({ policy: fallback, now: everyone });
	});
});
