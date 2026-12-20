<!-- Only for room.test.ts: the room of one incident, as the page shows it. -->
<script lang="ts">
	import { api, call, type IncidentDetail } from '#lib/api/index.ts';
	import { resource, type Resource } from '#lib/data/index.ts';
	import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
	import Toaster from '#lib/ui/Toaster.svelte';
	import Room from './Room.svelte';

	let { number }: { number: string } = $props();
	const detail: Resource<IncidentDetail> = resource(
		(signal) => call(api.GET('/api/v1/incidents/{id}', { params: { path: { id: number } }, signal })),
		{ on: ['incident.*', 'update.posted', 'check.changed'] }
	);
</script>

{#if detail.data}<Room {detail} />{/if}
<ConfirmHost />
<Toaster />
