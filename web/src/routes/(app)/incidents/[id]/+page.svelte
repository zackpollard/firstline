<script lang="ts">
	import { page } from '$app/state';
	import { api, call, type IncidentDetail } from '#lib/api/index.ts';
	import { resource, type Resource } from '#lib/data/index.ts';
	import { Loadable, PageTitle, Skeleton } from '#lib/ui/index.ts';
	import Room from './Room.svelte';

	// The address has the number, and everything else goes by the ID, so the incident is loaded first.
	const detail: Resource<IncidentDetail> = resource(
		(signal) => call(api.GET('/api/v1/incidents/{id}', { params: { path: { id: page.params['id']! } }, signal })),
		{
			on: ['incident.*', 'update.posted', 'check.changed'],
			when: (event) => {
				const shown = detail.data;
				if (shown?.incident.mergedInto && (event.type === 'incident.merged' || event.type === 'incident.reopened')) return true;
				if (!shown) return true; // What's being loaded may be older than this event.
				return event.incidentId === shown.incident.id || shown.checks.some((check) => check.id === event.objectId);
			}
		}
	);
	const incident = $derived(detail.data?.incident);
</script>

<PageTitle title={incident ? `#${incident.number} ${incident.title}` : 'Incident'} />

<Loadable from={detail}>
	{#snippet loading()}
		<div class="mt-9 max-w-xl"><Skeleton rows={6} /></div>
	{/snippet}
	{#snippet children(loaded)}
		{#key loaded.incident.id}<Room {detail} />{/key}
	{/snippet}
</Loadable>
