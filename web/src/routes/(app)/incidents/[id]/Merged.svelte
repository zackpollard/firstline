<script lang="ts">
	import { resolve } from '$app/paths';
	import type { IncidentRef } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import MergedInto from '#lib/room/MergedInto.svelte';
	import { session } from '#lib/session.svelte.ts';
	import { BackLink, Button, Notice, Status, Time } from '#lib/ui/index.ts';
	import By from './By.svelte';
	import MergeDialog from './MergeDialog.svelte';
	import { useRoom } from './room.svelte.ts';
	import { mergedInto } from './story.ts';

	let { into }: { into: IncidentRef } = $props();
	const room = useRoom();
	const incident = $derived(room.incident);
	const entry = $derived(room.timeline.findLast(mergedInto));
	const original = $derived(entry && mergedInto(entry));
	const closed = $derived(shared.overview.data && !shared.overview.data.incidents.some((i) => i.id === into.id));
	let separating = $state(false);
</script>

<header>
	<BackLink href={resolve('incidents')} label="Incidents" />
	<h1 tabindex="-1" class="text-4xl max-md:text-[2.75rem]">{incident.title}</h1>
	<p class="mt-2 flex items-baseline gap-3">
		<span class="sign figures text-xl text-ink-2">#{incident.number}</span>
		<Status group="severity" value={incident.severity} />
	</p>
	<Notice live class="mt-4">
		<p class="text-lg font-semibold"><MergedInto {into} /></p>
		<p class="text-sm text-ink-2">
			{#if incident.resolvedAt}<Time at={incident.resolvedAt} as="full" />{/if}
			{#if entry}
				by <By actor={entry.actor} />{/if}
		</p>
		{#if entry?.body}<p class="mt-2 wrap-anywhere whitespace-pre-line">{visible(entry.body)}</p>{/if}
		{#if session.can('responder')}
			{#if original && original !== into.number}
				<p class="mt-3">Separate <a class="link" href={resolve(`incidents/${original}`)}>#{original}</a> first.</p>
			{:else if closed}
				<p class="mt-3">To separate these, reopen #{into.number} first.</p>
			{:else}
				<Button class="mt-3" size="small" onclick={() => void (separating = true)}>Separate again</Button>
			{/if}
		{/if}
	</Notice>
	{#if incident.summary}<p class="mt-4 max-w-prose text-lg whitespace-pre-line">{incident.summary}</p>{/if}
</header>

{#if separating}<MergeDialog onclose={() => (separating = false)} />{/if}
