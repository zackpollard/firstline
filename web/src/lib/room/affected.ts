import type { Incident, IncidentComponent } from '#lib/api/index.ts';
import { compareTimes } from '#lib/format.ts';
import { word } from '#lib/words.ts';

type Impact = IncidentComponent['impact'];
type Part = Pick<IncidentComponent, 'impact' | 'checkImpact' | 'manualImpact' | 'worstImpact' | 'recoveredAt'>;

const level: Record<Impact, number> = { none: 0, degraded: 1, outage: 2 };
/** The worse of two, which is the one that counts. */
export const worse = (a: Impact, b: Impact): Impact => (level[a] >= level[b] ? a : b);
const called = (impact: Impact) => word('impact', impact).label.toLowerCase();

/** How bad it is for a component now, or how bad it got once that's over. The server clears the first of these when it ends. */
export const hit = (part: Part): Impact => (part.recoveredAt ? part.worstImpact : part.impact);

/** "Was an outage", for a component that works again. */
export function was(part: Part): string {
	return { none: 'Not affected', degraded: 'Was degraded', outage: 'Was down' }[part.worstImpact];
}

/**
 * What someone set by hand beside what the checks say, because the worse of the two counts. Undefined
 * when nothing was set, and then the checks decide alone.
 */
export function byHand({ manualImpact, checkImpact }: Part): string | undefined {
	if (!manualImpact) return undefined;
	const set = `Set to ${called(manualImpact)} by hand`;
	if (checkImpact === manualImpact) return `${set}, and its checks say the same.`;
	if (checkImpact === 'none') return `${set}. No check says so.`;
	return level[checkImpact] > level[manualImpact]
		? `${set}, but its checks say it's worse: ${called(checkImpact)}.`
		: `${set}. Its checks only say ${called(checkImpact)}.`;
}

/**
 * The component an incident is most likely about, as the server picks it: the one that's marked, or else the one that
 * joined first. Its escalation policy is the one that new pages go through.
 */
export function likelyCause<P extends Pick<IncidentComponent, 'componentId' | 'root' | 'addedAt'>>(
	parts: readonly P[]
): P | undefined {
	return (
		parts.find((part) => part.root) ??
		parts.toSorted((a, b) => compareTimes(a.addedAt, b.addedAt) || a.componentId.localeCompare(b.componentId))[0]
	);
}

/** The components whose impact someone set by hand. Each of them keeps an incident from ending by itself. */
export const setByHand = (incident: Pick<Incident, 'components'>) => incident.components.filter((part) => part.manualImpact);
