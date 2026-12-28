<script lang="ts">
	import { resolve } from '$app/paths';
	import { api, call } from '#lib/api/index.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import MergedInto from '#lib/room/MergedInto.svelte';

	let { id, short = false }: { id: string; short?: boolean } = $props();
	const incident = resource(
		async (signal) => {
			if (!id.startsWith('inc_')) return null;
			return (await call(api.GET('/api/v1/incidents/{id}', { params: { path: { id } }, signal }))).incident;
		},
		{ on: ['incident.*'], when: (e) => e.incidentId === id || e.type === 'incident.merged' || e.type === 'incident.reopened' }
	);
	const known = $derived(id.startsWith('mem_') ? shared.memories.data?.find((m) => m.id === id) : undefined);
	// An incoming link can come from a retired memory, which isn't in the active list.
	const other = resource(
		async (signal) => {
			if (!id.startsWith('mem_') || known || !shared.memories.data) return null;
			return (await call(api.GET('/api/v1/memories/{id}', { params: { path: { id } }, signal }))).memory;
		},
		{ on: ['memory.changed'] }
	);
</script>

{#if id.startsWith('inc_')}
	<a class="link wrap-anywhere" href={resolve(`incidents/${incident.data?.number ?? id}`)}>
		{#if incident.data}#{incident.data.number}{short ? '' : ' ' + visible(incident.data.title)}{:else}{id}{/if}
	</a>
	{#if incident.data?.mergedInto}
		· <MergedInto into={incident.data.mergedInto} />{/if}
{:else if id.startsWith('rbk_')}
	<a class="link wrap-anywhere" href={resolve(`runbooks/${id}`)}>
		{visible(shared.runbooks.data?.find((b) => b.id === id)?.title ?? id)}
	</a>
{:else if !known && other.error?.status === 404}
	A deleted memory
{:else}
	<a class="link wrap-anywhere" href={resolve(`memory/${id}`)}>
		{visible(known?.title ?? other.data?.title ?? id)}
	</a>{#if !known && other.data?.status === 'retired'}{' '}(retired){/if}
{/if}
