import type { EscalationPolicy, OnCall, OnCallNow, OnCallPerson, User } from '#lib/api/index.ts';
import { hoursAt } from './hours.ts';
import { turnAt } from './schedule.ts';

/** What happens at one step of an escalation policy if a page went out this minute. */
export interface Rung {
	step: number;
	people: (OnCallPerson & { state: 'paged' | 'off-hours' | 'unreachable' })[];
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
		const people = (now.steps[step]?.people ?? []).map((person) => ({
			...person,
			state: !urgent && !person.inHours ? ('off-hours' as const) : person.channels ? ('paged' as const) : ('unreachable' as const)
		}));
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

/** The policy that pages use, with who it reaches now. Only the default is ever used. */
export function inUse(oncall: OnCall): { policy: EscalationPolicy; now: OnCallNow } {
	const policy = oncall.policies.find((p) => p.isDefault) ?? fallback;
	const now = oncall.now.find((n) => n.policyId === policy.id) ?? { policyId: policy.id, heldUntil: null, steps: [] };
	return { policy, now };
}

/** When someone's hours or turn next changes, after which who'd be paged has to be asked again. */
export function nextChange(oncall: OnCall, people: readonly User[], now: number): number | undefined {
	const rotas = oncall.rotas.flatMap((rota) => turnAt(rota, oncall.overrides, now)?.to ?? []);
	const hours = people.flatMap((person) => hoursAt(person.hours, person.timezone, now).changes ?? []);
	const ahead = [...rotas, ...hours].filter((at) => at > now);
	return ahead.length ? Math.min(...ahead) : undefined;
}
