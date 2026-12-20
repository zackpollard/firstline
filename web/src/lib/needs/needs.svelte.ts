import type { Page } from '#lib/api/index.ts';
import { names, shared } from '#lib/data/shared.svelte.ts';
import { listed } from '#lib/format.ts';
import { session } from '#lib/session.svelte.ts';
import { collectNeeds, type NeedGroup } from './collect.ts';

/** What Firstline needs from a person right now, wherever they are in the app. */
class Needs {
	/** Whether the sheet with the details is open. */
	open = $state(false);

	readonly groups = $derived(shared.waiting.data ? collectNeeds(shared.waiting.data) : []);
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

/** The open incident a need belongs to, for its number and title. */
export function incidentOf(incidentId: string | null) {
	return shared.overview.data?.incidents.find((incident) => incident.id === incidentId);
}

/**
 * How the messages of the pages went, by page. Undefined after a load that failed: what was true before it
 * may have changed, and whether anybody was told is nothing to be wrong about.
 */
export const delivered = () => (shared.deliveries.error ? undefined : shared.deliveries.data?.known);

/** How the messages of one page went. A page that comes from a room has them already. Undefined while it isn't known. */
export const deliveriesOf = (page: Page) => page.deliveries ?? delivered()?.get(page.id);

/** Whether finding that out failed. Then it has to be said, because silence means that a page got through. */
export function reachUnknown(page: Page): boolean {
	if (page.status !== 'active' || page.deliveries) return false;
	return shared.deliveries.error !== undefined || shared.deliveries.data?.unknown.has(page.id) === true;
}

/** The same in as few words as there's room for beside the number on a phone: "Acknowledge, approve and answer". */
export function shortHeadline(group: NeedGroup): string {
	if (group.needs.length === 1) return headline(group);
	const verbs = { page: 'acknowledge', approval: 'approve', question: 'answer' };
	const sentence = listed([...new Set(group.needs.map((need) => verbs[need.kind]))]);
	return sentence.charAt(0).toUpperCase() + sentence.slice(1);
}

/** What to do about a group, as one sentence: "Acknowledge the page, approve docker_restart and answer a question". */
export function headline(group: NeedGroup): string {
	const todo = group.needs.map((need) => {
		switch (need.kind) {
			case 'page':
				return need.page.status === 'exhausted' ? 'acknowledge the page that nobody answered' : 'acknowledge the page';
			case 'approval':
				return `approve ${need.call.tool}${need.call.runnerId ? ` on ${names.runner(need.call.runnerId)}` : ''}`;
			case 'question':
				return 'answer a question';
		}
	});
	const sentence = listed(todo);
	return sentence.charAt(0).toUpperCase() + sentence.slice(1);
}
