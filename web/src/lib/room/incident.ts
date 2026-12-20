import type { Check, Incident, IncidentCheck, Page, Question, Run, Settings, ToolCall } from '#lib/api/index.ts';
import { compareTimes, listed, plural, spokenDuration } from '#lib/format.ts';

export const severityRank: Record<Incident['severity'], number> = { minor: 1, major: 2, critical: 3 };

/** Open incidents in the order someone should look at them: what waits for a person, then the worst, then the newest. */
export function mostPressing(incidents: readonly Incident[], waiting: ReadonlySet<string | null>): Incident[] {
	return incidents.toSorted(
		(a, b) =>
			Number(waiting.has(b.id)) - Number(waiting.has(a.id)) ||
			severityRank[b.severity] - severityRank[a.severity] ||
			compareTimes(b.activeSince, a.activeSince)
	);
}

/** Whether an incident of this severity pages whoever is on call as soon as it opens or rises to it. */
export function pagesAt(severity: Incident['severity'], from: Settings['paging']['onOpenSeverity'] | undefined): boolean {
	return from !== undefined && from !== 'never' && severityRank[severity] >= severityRank[from];
}

/** Whether a check holds its incident open: the server refuses to resolve while one does. */
export function holdsOpen(check: Check): boolean {
	return check.state === 'firing' && !check.muted && (check.impact ?? check.reportedImpact) !== 'none';
}

/** The checks of an incident, the ones that still fail first, each with when it joined and cleared. */
export function checksOf(checks: readonly Check[], links: readonly IncidentCheck[], incident: Pick<Incident, 'status'>) {
	return links
		.flatMap((link) => {
			const check = checks.find((c) => c.id === link.checkId);
			return check ? [{ check, link, failing: incident.status !== 'resolved' && !link.clearedAt && holdsOpen(check) }] : [];
		})
		.sort((a, b) => Number(b.failing) - Number(a.failing) || compareTimes(a.link.joinedAt, b.link.joinedAt));
}

/** What else ends when an incident is resolved, so nobody is surprised by it. */
export function resolvingEnds(room: {
	toolCalls: readonly ToolCall[];
	questions: readonly Question[];
	pages: readonly Page[];
	runs: readonly Run[];
}): string[] {
	const pending = room.toolCalls.filter((c) => c.status === 'pending_approval');
	const open = room.questions.filter((q) => q.status === 'open').length;
	return [
		...(pending.length
			? [`${listed(pending.map((c) => c.tool))} won't run, because nobody approved ${pending.length === 1 ? 'it' : 'them'}.`]
			: []),
		...(open ? [`${plural(open, 'open question')} from the responder ${open === 1 ? 'is' : 'are'} withdrawn.`] : []),
		...(room.pages.some((p) => p.status === 'active' || p.status === 'held') ? ['Paging stops.'] : []),
		...(room.runs.some((r) => !r.endedAt) ? ['The responder stops working on it.'] : [])
	];
}

export interface Resolution {
	automatic: boolean;
	holdResolve: boolean;
	ownerKind: Incident['ownerKind'];
	/** "you have" or "Tom has", when a person owns it. */
	owner: string;
	failing: number;
	/** The responder is in the middle of something, or asked something nobody has answered. */
	working: boolean;
	asking: boolean;
	/** The setting: how long everything has to be fine. */
	resolveSeconds: number;
}

/** When an open incident ends, in a sentence, with the reason when it doesn't end by itself. */
export function resolvesWhen(it: Resolution): string {
	const byHand = 'It stays open until someone resolves it';
	if (it.holdResolve) return `${byHand}, because that was asked for here.`;
	if (!it.automatic) return `${byHand}, because it was opened by hand.`;
	if (it.ownerKind === 'user') return `${byHand}, because ${it.owner} it.`;
	const time = spokenDuration(it.resolveSeconds);
	if (it.failing) return `It resolves by itself once every check has been fine for ${time}.`;
	if (it.asking) return 'Every check is fine. It resolves by itself once what the responder asked is dealt with.';
	if (it.working) return 'Every check is fine. It resolves by itself once the responder has finished.';
	return `Every check is fine. It resolves by itself when that has lasted ${time}.`;
}

/**
 * The page that still needs someone: the live one, or the newest one if everybody was tried and nobody
 * answered. The list of what's waiting leaves the second kind out, although it's the more pressing.
 */
export function unansweredPage(pages: readonly Page[], incident: Pick<Incident, 'status' | 'activeSince'>): Page | undefined {
	if (incident.status === 'resolved') return undefined;
	const newest = pages.toSorted((a, b) => compareTimes(b.createdAt, a.createdAt))[0];
	if (!newest || compareTimes(newest.createdAt, incident.activeSince) < 0) return undefined;
	return newest.status === 'active' || newest.status === 'held' || newest.status === 'exhausted' ? newest : undefined;
}
