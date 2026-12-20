import { api, call } from '#lib/api/index.ts';
import { SharedResource } from './resource.svelte.ts';

/**
 * Data that several parts of the app show at once. Pages read it like any other resource,
 * `shared.components.data`, and it's only loaded once.
 */
export const shared = {
	overview: new SharedResource((signal) => call(api.GET('/api/v1/overview', { signal })), {
		on: [
			'incident.*',
			'component.status',
			'components.changed',
			'check.changed',
			'maintenance.changed',
			'run.changed',
			'settings.changed'
		],
		every: 2_000
	}),
	/** Approvals, open questions and pages nobody has acknowledged, with how the messages of their current round went. */
	waiting: new SharedResource((signal) => call(api.GET('/api/v1/waiting', { signal })), {
		on: ['toolcall.changed', 'question.changed', 'page.changed', 'incident.resolved'],
		every: 500
	}),
	components: new SharedResource((signal) => call(api.GET('/api/v1/components', { signal })), {
		on: ['component.status', 'components.changed'],
		every: 1_000
	}),
	groups: new SharedResource((signal) => call(api.GET('/api/v1/groups', { signal })), { on: ['components.changed'] }),
	runners: new SharedResource((signal) => call(api.GET('/api/v1/runners', { signal })), { on: ['runner.changed'] }),
	users: new SharedResource((signal) => call(api.GET('/api/v1/users', { signal })), { on: ['settings.changed'] }),
	settings: new SharedResource((signal) => call(api.GET('/api/v1/settings', { signal })), { on: ['settings.changed'] })
};

export function clearShared() {
	for (const resource of Object.values(shared)) resource.clear();
}

/** Names for IDs. They're reactive: "…" until the list is here, and words when the object is gone. */
export const names = {
	component: (id: string) => nameIn(shared.components.data, id, 'a removed component'),
	runner: (id: string) => nameIn(shared.runners.data, id, 'a removed runner'),
	user: (id: string) => nameIn(shared.users.data, id, 'someone who left')
};

function nameIn(list: readonly { id: string; name: string }[] | undefined, id: string, gone: string): string {
	if (!list) return '…';
	return list.find((item) => item.id === id)?.name ?? gone;
}
