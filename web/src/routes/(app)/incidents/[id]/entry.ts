import type { TimelineEntry } from '#lib/api/index.ts';
import { visible } from '#lib/format.ts';
import { reference, together } from './story.ts';

/** A line of the story: what it says, and where whoever did it goes in the sentence. */
export interface Said {
	text: string;
	/** "Ada took it", "Severity: Major by Ada", or "Photos is affected, according to Ada". */
	by?: 'first' | 'last' | 'source';
}

/** Names for the IDs that an entry carries. */
export interface Called {
	user: (id: string) => string;
	component: (id: string) => string;
	/** Undefined for a check that's gone. */
	check: (id: string) => string | undefined;
}

/**
 * The server's entries in words that read well with a name in them. Its titles leave out who it's about where an
 * ID has to do, and "Photos is affected by Ada" would say something else than it means.
 */
export function wordsOf(entry: TimelineEntry, called: Called, timeline: readonly TimelineEntry[] = []): Said {
	const title = visible(entry.title);
	const person = entry.actor.kind === 'user';

	if (entry.kind === 'owner') {
		const ended = /because the owner's account was (disabled|deleted)$/.exec(entry.title)?.[1];
		if (ended)
			return { text: `Nobody has it any more, because the account of ${called.user(reference(entry, 'fromId'))} was ${ended}` };
		const did = { user: 'took it', agent: 'gave it to the responder', none: 'let go of it' }[reference(entry, 'to')];
		if (person && did) return { text: did, by: 'first' };
	}

	if (entry.kind === 'component') {
		const [from, to] = [reference(entry, 'movedFrom'), reference(entry, 'movedTo')];
		if (from && to) {
			const check = called.check(reference(entry, 'checkId'));
			const named = check ? `the check “${visible(check)}”` : 'a check';
			const [old, next] = [called.component(from), called.component(to)];
			if (person) return { text: `moved ${named} from ${old} to ${next}, so ${old} is no longer part of this`, by: 'first' };
			return { text: `${capital(named)} belongs to ${next} and not to ${old}, so ${old} is no longer part of this` };
		}
		if (cameBack(entry, timeline)) {
			const how = reference(entry, 'to') === 'outage' ? 'down' : 'degraded';
			const name = called.component(reference(entry, 'componentId'));
			return { text: `${name} counts as ${how} again, because someone had set that by hand before this was resolved` };
		}
		if (entry.actor.kind !== 'system' && / (is|are) (affected|the likely cause)| recovered$| impact changed /.test(entry.title))
			return { text: title, by: 'source' };
	}

	// "Their" needs somebody before it.
	if (person && / with their passkey "/.test(entry.title))
		return { text: title.charAt(0).toLowerCase() + title.slice(1), by: 'first' };

	// A title that gives the reason has no room for a name. What the responder did itself starts with its name.
	const complete =
		entry.actor.kind === 'system' ||
		/ because /.test(entry.title) ||
		(entry.actor.kind === 'agent' && /^The responder /.test(entry.title)) ||
		(entry.kind === 'page' && / (saw the page|has it), /.test(entry.title));
	return complete ? { text: title } : { text: title, by: 'last' };
}

const capital = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

/** Whether an impact wasn't set now, but came back when someone reopened the incident. */
function cameBack(entry: TimelineEntry, timeline: readonly TimelineEntry[]): boolean {
	return (
		reference(entry, 'manualImpact') !== '' &&
		reference(entry, 'from') === 'none' &&
		timeline.some(
			(e) => e.kind === 'reopened' && e.seq < entry.seq && e.actor.id === entry.actor.id && together(e.createdAt, entry.createdAt)
		)
	);
}

/** The components whose hand-set impact comes back when a person reopens the incident. */
export function restoredOnReopening(timeline: readonly TimelineEntry[]): string[] {
	const last = timeline.findLast((entry) => entry.kind === 'resolved');
	const { clearedImpacts } = (last?.data ?? {}) as { clearedImpacts?: Record<string, string> };
	return Object.keys(clearedImpacts ?? {});
}
