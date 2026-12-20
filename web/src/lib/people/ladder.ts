import type { Component, EscalationPolicy, OnCall, OnCallNow, OnCallPerson, User } from '#lib/api/index.ts';
import { hoursAt } from './hours.ts';
import { turnAt } from './schedule.ts';

/** What happens at one step of an escalation policy if a page went out this minute. */
export interface Rung {
	step: number;
	people: (OnCallPerson & {
		state: 'paged' | 'off-hours' | 'urgent-only' | 'unreachable';
		/** How many ways a page of this kind has to reach them. */
		ways: number;
	})[];
	/** Minutes after the page was raised, or null when the step tells nobody and is passed over. */
	after: number | null;
	wait: number;
}

/**
 * Plays a page through a policy. Steps that reach nobody don't wait: the next one starts at once,
 * which is what makes the times differ from simply adding up the waits.
 */
export function ladder(policy: Pick<EscalationPolicy, 'steps'>, now: OnCallNow, urgent: boolean): Rung[] {
	let after = 0;
	return policy.steps.map(({ waitMinutes }, step) => {
		const people = (now.steps[step]?.people ?? []).map((person) => {
			const ways = urgent ? person.urgentChannels : person.channels;
			if (!urgent && !person.inHours) return { ...person, ways, state: 'off-hours' as const };
			const missed = person.urgentChannels ? ('urgent-only' as const) : ('unreachable' as const);
			return { ...person, ways, state: ways ? ('paged' as const) : missed };
		});
		const reaches = people.some((person) => person.state === 'paged');
		const rung = { step, people, after: reaches ? after : null, wait: waitMinutes };
		if (reaches) after += waitMinutes;
		return rung;
	});
}

/** Minutes until a policy gives up, when nobody is skipped. */
export const roundMinutes = (policy: Pick<EscalationPolicy, 'steps'>) =>
	policy.steps.reduce((sum, step) => sum + (step.waitMinutes || 0), 0);

/** What the server does when no policy is marked as the default. */
export const fallback: EscalationPolicy = {
	id: '',
	slug: '',
	name: 'Every admin',
	isDefault: true,
	steps: [{ targets: [], waitMinutes: 5 }],
	repeat: 2,
	managed: false,
	createdAt: '',
	updatedAt: ''
};

/**
 * The policy that a page goes through, with who it reaches now. A page that's out has its own. A new one takes that of
 * the component that's likely the cause, or the default when that has none.
 */
export function policyOf(oncall: OnCall, id?: string | null): { policy: EscalationPolicy; now: OnCallNow } {
	const policy = (id && oncall.policies.find((p) => p.id === id)) || (oncall.policies.find((p) => p.isDefault) ?? fallback);
	const now = oncall.now.find((n) => n.policyId === policy.id) ?? { policyId: policy.id, heldUntil: null, steps: [] };
	return { policy, now };
}

/** Which components say that pages about them go through a policy. The default also takes all that say nothing. */
export const usersOf = <C extends Pick<Component, 'escalationPolicyId'>>(policyId: string, components: readonly C[]): C[] =>
	components.filter((c) => c.escalationPolicyId === policyId);

/** When someone's hours or turn next changes, after which who'd be paged has to be asked again. */
export function nextChange(oncall: OnCall, people: readonly User[], now: number): number | undefined {
	const rotas = oncall.rotas.flatMap((rota) => turnAt(rota, oncall.overrides, now)?.to ?? []);
	const hours = people.flatMap((person) => hoursAt(person.hours, person.timezone, now).changes ?? []);
	const ahead = [...rotas, ...hours].filter((at) => at > now);
	return ahead.length ? Math.min(...ahead) : undefined;
}
