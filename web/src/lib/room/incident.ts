import type { Check, Component, Incident, IncidentCheck, Page, Question, Run, Settings, ToolCall } from '#lib/api/index.ts';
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

/** How long a resolved incident took, from when it first opened. A short while in between when all was well counts too. */
export function lasted(incident: Pick<Incident, 'openedAt' | 'resolvedAt'>): number {
	return incident.resolvedAt ? Date.parse(incident.resolvedAt) - Date.parse(incident.openedAt) : 0;
}

/**
 * Whether Firstline pages for an incident of this severity when it opens or rises to it. On
 * `auto` that depends on whether the responder could take it instead: without one, major ones page too.
 */
export function pagesAt(
	severity: Incident['severity'],
	from: Settings['paging']['onOpenSeverity'] | undefined,
	responderReady: boolean
): boolean {
	if (from === undefined || from === 'never') return false;
	const least = from === 'auto' ? (responderReady ? 'critical' : 'major') : from;
	return severityRank[severity] >= severityRank[least];
}

type Paging = Pick<Settings['paging'], 'onOpenSeverity' | 'alwaysSeverity'>;

/** What ignores working hours: a severity that always pages, or a component that does. */
function isUrgent(
	severity: Incident['severity'],
	always: Paging['alwaysSeverity'],
	affected: readonly Pick<Component, 'alwaysPage'>[]
) {
	return (
		affected.some((component) => component.alwaysPage) || (always !== 'never' && severityRank[severity] >= severityRank[always])
	);
}

interface Raised {
	severity: Incident['severity'];
	paging: Paging | undefined;
	responderReady: boolean;
	affected: readonly Pick<Component, 'alwaysPage'>[];
}

/** Who hears about an incident that opens with this severity. Undefined when nobody is paged for it. */
export function openingPages({ severity, paging, responderReady, affected }: Raised): string | undefined {
	if (!paging || !pagesAt(severity, paging.onOpenSeverity, responderReady)) return undefined;
	return isUrgent(severity, paging.alwaysSeverity, affected)
		? 'Whoever is on call is paged, whatever the hour.'
		: 'Whoever is on call is paged. While nobody is in working hours, that waits until someone is.';
}

/**
 * Who hears about it when the severity of an open incident goes up. An incident has one page at a time, and
 * the server adds to that instead of sending new messages, unless it becomes urgent by it. It pages once for
 * each severity since the incident opened, also when the severity went down in between.
 */
export function raisingPages(
	raised: Raised,
	incident: Pick<Incident, 'severity' | 'activeSince'>,
	pages: readonly Pick<Page, 'status' | 'urgency' | 'reasons'>[]
): string | undefined {
	const { severity, paging, affected } = raised;
	if (!paging || severityRank[severity] <= severityRank[incident.severity]) return undefined;
	const live = pages.find((page) => page.status === 'active' || page.status === 'held');
	if (live && live.urgency !== 'urgent' && isUrgent(severity, paging.alwaysSeverity, affected))
		return live.status === 'held'
			? 'The page that waits for working hours becomes urgent and goes out now.'
			: 'The page that is out already becomes urgent and starts over, whatever the hour.';
	const opening = openingPages(raised);
	if (!opening) return undefined;
	const before = pages.some(({ reasons }) =>
		reasons.some(
			(reason) =>
				reason.kind === 'severity' &&
				compareTimes(reason.at, incident.activeSince) >= 0 &&
				severityRank[reason.severity ?? 'minor'] >= severityRank[severity]
		)
	);
	if (before) return "There was a page for this severity already, so Firstline doesn't raise another.";
	if (live?.status === 'held')
		return 'Firstline adds this to the page that waits for working hours. Nobody is paged before that.';
	if (live) return 'Firstline adds this to the page that is out already, and sends no new message for it.';
	return opening;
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

/** Whether a script or a network connection that someone approved hasn't ended yet. Taking the incident or resolving it stops that. */
export const commandUnderway = (calls: readonly Pick<ToolCall, 'tool' | 'status'>[]): boolean =>
	calls.some(
		({ tool, status }) =>
			(tool === 'run_command' || tool === 'docker_network_connect') && (status === 'approved' || status === 'running')
	);

/** What else ends when an incident is resolved, so nobody is surprised by it. */
export function resolvingEnds(room: {
	toolCalls: readonly ToolCall[];
	questions: readonly Question[];
	pages: readonly Page[];
	runs: readonly Run[];
	/** The names of the components whose impact someone set by hand. */
	byHand?: readonly string[];
}): string[] {
	const pending = room.toolCalls.filter((c) => c.status === 'pending_approval');
	const open = room.questions.filter((q) => q.status === 'open').length;
	return [
		...(commandUnderway(room.toolCalls) ? ["An approved command that hasn't ended yet is stopped, even halfway."] : []),
		...(pending.length
			? [`${listed(pending.map((c) => c.tool))} won't run, because nobody approved ${pending.length === 1 ? 'it' : 'them'}.`]
			: []),
		...(open ? [`${plural(open, 'open question')} from the responder ${open === 1 ? 'is' : 'are'} withdrawn.`] : []),
		...(room.pages.some((p) => p.status === 'active' || p.status === 'held') ? ['Paging stops.'] : []),
		...(room.runs.some((r) => !r.endedAt) ? ['The responder stops working on it.'] : []),
		...(room.byHand?.length ? [`The impact that was set by hand on ${listed(room.byHand)} is cleared.`] : [])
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
	/** The names of the components whose impact someone set by hand. Firstline never clears that by itself. */
	byHand: readonly string[];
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
	const set = listed(it.byHand);
	if (it.failing) {
		const also = set && ` and the impact that was set by hand on ${set} is cleared`;
		return `It resolves by itself once every check has been fine for ${time}${also}.`;
	}
	if (set) {
		const works = it.byHand.length === 1 ? 'works' : 'work';
		return `No check fails any more, but it stays open because someone set the impact on ${set} by hand. Clear that when ${set} ${works}, or resolve the incident yourself.`;
	}
	if (it.asking) return 'No check fails any more. It resolves by itself once what the responder asked is dealt with.';
	if (it.working) return 'No check fails any more. It resolves by itself once the responder has finished.';
	return `No check fails any more. It resolves by itself when that has lasted ${time}.`;
}

/**
 * The page that still needs someone: the live one, or the newest one if its escalation ended and nobody
 * answered. `GET /waiting` has the same pages, but not how the messages of each one went.
 */
export function unansweredPage(pages: readonly Page[], incident: Pick<Incident, 'status' | 'activeSince'>): Page | undefined {
	if (incident.status === 'resolved') return undefined;
	const newest = pages.toSorted((a, b) => compareTimes(b.createdAt, a.createdAt))[0];
	if (!newest || compareTimes(newest.createdAt, incident.activeSince) < 0) return undefined;
	return newest.status === 'active' || newest.status === 'held' || newest.status === 'exhausted' ? newest : undefined;
}
