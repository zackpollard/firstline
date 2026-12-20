import type { OnCall } from '#lib/api/index.ts';
import { dateAndTime, listed, plural } from '#lib/format.ts';
import { ladder, policyOf } from '#lib/people/ladder.ts';

/** Who would hear about a page sent now: "Pages Tom straight away, then Priya after 10 minutes, until someone acknowledges." */
export function whoHears(
	onCall: OnCall,
	name: (userId: string) => string,
	urgent: boolean,
	/** Of the page that's out, or of the component that's likely the cause. */
	policyId?: string | null
): string {
	const { policy, now } = policyOf(onCall, policyId);
	if (!urgent && now.heldUntil) {
		return `Nobody is in working hours, so this waits until ${dateAndTime(now.heldUntil)}. An urgent page goes out now.`;
	}
	const told = new Set<string>();
	const parts = ladder(policy, now, urgent).flatMap((rung) => {
		const first = rung.people.filter((p) => p.state === 'paged' && !told.has(p.userId)).map((p) => p.userId);
		for (const id of first) told.add(id);
		if (!first.length) return [];
		return `${listed([...new Set(first)].map(name), 4)} ${rung.after ? `after ${plural(rung.after, 'minute')}` : 'straight away'}`;
	});
	const [first, ...later] = parts;
	if (!first) {
		return !urgent && ladder(policy, now, true).some((rung) => rung.after !== null)
			? 'Only an urgent page would reach anyone now. This one would reach nobody.'
			: 'Nobody on the escalation policy has a way to be paged, so this would reach no one.';
	}
	return `Pages ${later.length ? `${first}, then ${listed(later, 4)}` : first}, until someone acknowledges.`;
}
