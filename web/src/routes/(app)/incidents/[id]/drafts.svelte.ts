import { session } from '#lib/session.svelte.ts';

/**
 * What someone has typed and not sent, for each incident and each audience. They never share a text,
 * and they survive a look at another page.
 */
class Drafts {
	responder = $state('');
	note = $state('');
	public = $state('');
	postmortem = $state<string>();
	/** Who the composer writes to. Writing to the public isn't a choice here; that has a dialog of its own. */
	to = $state<'responder' | 'note'>('responder');
}

const kept = new Map<string, Drafts>();

export function drafts(incidentId: string): Drafts {
	const key = `${session.user.id} ${incidentId}`;
	let found = kept.get(key);
	if (!found) kept.set(key, (found = new Drafts()));
	return found;
}
