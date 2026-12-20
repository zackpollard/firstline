import { describe, expect, it } from 'vitest';
import { fallback, ladder, policyOf, usersOf } from './ladder.ts';

const person = (userId: string, inHours: boolean, channels = 1, urgentChannels = channels) => ({
	...{ userId, inHours, channels, urgentChannels, viaRotaId: null, nextHours: inHours ? null : '2026-12-21T09:00:00Z' }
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

	it('counts the channels that take this kind of page', () => {
		const call = { ...now, steps: [{ people: [person('ada', true, 0, 1), person('grace', true, 1, 2)] }] };
		const states = (urgent: boolean) => ladder(policy, call, urgent)[0]!.people.map((p) => [p.state, p.ways]);
		expect(states(false)).toEqual([
			['urgent-only', 0],
			['paged', 1]
		]);
		expect(states(true)).toEqual([
			['paged', 1],
			['paged', 2]
		]);
	});

	it('takes the policy of the page or component, or the default, or every admin when there is none', () => {
		const other = { ...policy, id: 'esc_2', isDefault: false };
		const theirs = { ...now, policyId: 'esc_2' };
		const all = { rotas: [], overrides: [], policies: [other, policy], now: [now, theirs] };
		expect(policyOf(all)).toEqual({ policy, now });
		expect(policyOf(all, 'esc_2')).toEqual({ policy: other, now: theirs });
		expect(policyOf(all, 'deleted')).toEqual({ policy, now });
		const everyone = { ...now, policyId: '' };
		expect(policyOf({ ...all, policies: [other], now: [everyone] })).toEqual({ policy: fallback, now: everyone });
	});

	it('knows which components chose a policy', () => {
		const components = [{ escalationPolicyId: 'esc_2' }, { escalationPolicyId: null }];
		expect(usersOf('esc_2', components)).toEqual([components[0]]);
		expect(usersOf('esc_1', components)).toEqual([]);
	});
});
