import { api, call } from '#lib/api/index.ts';
import { resource } from '#lib/data/index.ts';

// Lists that more than one of these pages needs. Call them while a component initialises, like `resource`.

export const loadChecks = () =>
	resource((signal) => call(api.GET('/api/v1/checks', { signal })), {
		on: ['check.changed', 'incident.merged', 'incident.resolved', 'incident.reopened', 'maintenance.changed'],
		every: 2_000
	});

/** The first message from a source is a `settings.changed`. Later ones are only told when they change a check. */
export const loadSources = () =>
	resource((signal) => call(api.GET('/api/v1/sources', { signal })), { on: ['check.changed', 'settings.changed'], every: 2_000 });

export const loadRunbooks = () =>
	resource((signal) => call(api.GET('/api/v1/runbooks', { signal })), { on: ['settings.changed'] });

export const loadMaintenance = () =>
	resource((signal) => call(api.GET('/api/v1/maintenance', { signal })), { on: ['maintenance.changed'] });
