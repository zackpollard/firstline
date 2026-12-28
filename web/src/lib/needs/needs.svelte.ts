import type { Page, ToolCall } from '#lib/api/index.ts';
import { names, shared } from '#lib/data/shared.svelte.ts';
import { listed } from '#lib/format.ts';
import { session } from '#lib/session.svelte.ts';
import { collectNeeds, type Need, type NeedGroup } from './collect.ts';

/** What Firstline needs from a person right now, wherever they are in the app. */
class Needs {
	/** Whether the sheet with the details is open. */
	open = $state(false);

	readonly groups = $derived(
		shared.waiting.data
			? collectNeeds({
					...shared.waiting.data,
					approvals: shared.waiting.data.approvals.filter((c) => c.tool !== 'propose_change' || session.can('admin'))
				})
			: []
	);
	/** What the responder would still like to know, newest first. It asks nothing of anybody right now. */
	readonly later = $derived((shared.waiting.data?.questions ?? []).filter((question) => question.quiet).toReversed());
	/** Rules that the responder would like to have. Only an admin can answer them, any time, and nothing waits for it. */
	readonly suggestions = $derived(shared.waiting.data?.suggestions ?? []);
	/** False until the list was loaded, and when the last try failed. Then "nothing" means nothing. */
	readonly sure = $derived(shared.waiting.data !== undefined && shared.waiting.error === undefined);
	/** Everything that's waiting for someone. */
	readonly total = $derived(this.groups.reduce((sum, group) => sum + group.needs.length, 0));

	/** How many of them this person can deal with. Viewers can't deal with any. */
	get count(): number {
		return session.can('responder') ? this.total : 0;
	}
}

export const needs = new Needs();

/** The incident a need belongs to, for its number and title. */
export function incidentOf(incidentId: string | null) {
	const overview = shared.overview.data;
	return (
		overview?.incidents.find((incident) => incident.id === incidentId) ??
		overview?.recent.find((incident) => incident.id === incidentId)
	);
}

/**
 * How the messages of a page went. Undefined after a load that failed: what was true before it may have changed,
 * and whether anybody was told is nothing to be wrong about.
 */
export const deliveriesOf = (page: Page) => (shared.waiting.error ? undefined : (page.deliveries ?? []));

/** Whether that isn't known. Then it has to be said, because silence means that a page got through. */
export const reachUnknown = (page: Page): boolean => page.status === 'active' && !deliveriesOf(page);

/** Whether a call waits for an admin's yes, and whoever is signed in isn't one. A responder can still say no. */
export const needsAdmin = (call: Pick<ToolCall, 'adminOnly'>): boolean => !!call.adminOnly && !session.can('admin');

/** The same in as few words as there's room for beside the number on a phone: "Acknowledge, approve and answer". */
export function shortHeadline(group: NeedGroup): string {
	if (group.needs.length === 1) return headline(group);
	const verbs = { page: 'acknowledge', approval: 'approve', question: 'answer' };
	const verb = (need: Need) => (need.kind === 'approval' && needsAdmin(need.call) ? 'get an admin' : verbs[need.kind]);
	const sentence = listed([...new Set(group.needs.map(verb))]);
	return sentence.charAt(0).toUpperCase() + sentence.slice(1);
}

/** What to do about a group, as one sentence: "Acknowledge the page, approve docker_restart and answer a question". */
export function headline(group: NeedGroup): string {
	const todo = group.needs.map((need) => {
		switch (need.kind) {
			case 'page':
				return need.page.status === 'exhausted' ? 'acknowledge the page that nobody answered' : 'acknowledge the page';
			case 'approval':
				if (need.call.tool === 'propose_change') return 'review a proposed change';
				return `${needsAdmin(need.call) ? 'get an admin to ' : ''}approve ${need.call.tool}${need.call.runnerId ? ` on ${names.runner(need.call.runnerId)}` : ''}`;
			case 'question':
				return 'answer a question';
		}
	});
	const sentence = listed(todo);
	return sentence.charAt(0).toUpperCase() + sentence.slice(1);
}
