<!--
  The incident room. On wide screens the situation and what can be done about it are on the left, and the
  story runs on the right for the full height, with its newest end and the composer always on screen.
  On phones it's one column: what's wrong, what's needed, the story, and then the rest.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import type { IncidentDetail } from '#lib/api/index.ts';
	import type { Resource } from '#lib/data/index.ts';
	import { needs } from '#lib/needs/needs.svelte.ts';
	import Actions from './Actions.svelte';
	import Details from './Details.svelte';
	import Merged from './Merged.svelte';
	import Needs from './Needs.svelte';
	import { focusIfLost, Problem, Skeleton } from '#lib/ui/index.ts';
	import { provideRoom, RoomState } from './room.svelte.ts';
	import Situation from './Situation.svelte';
	import Story from './Story.svelte';

	let { detail }: { detail: Resource<IncidentDetail> } = $props();
	const room = provideRoom(new RoomState(untrack(() => detail)));

	// On a phone the menu can be several screens below the banner.
	let top: HTMLElement;
	let wasMerged = !!room.incident.mergedInto;
	$effect(() => {
		const merged = !!room.incident.mergedInto;
		if (merged === wasMerged) return;
		wasMerged = merged;
		focusIfLost(() => top.querySelector('h1'));
		if (merged) top.scrollIntoView({ block: 'start' });
	});
</script>

<div
	class="grid grid-cols-1 gap-x-12 gap-y-10 xl:grid-cols-[minmax(0,5fr)_minmax(0,6fr)] xl:grid-rows-[auto_1fr]"
	style:--above={needs.count ? '6.25rem' : '2rem'}
	style:--strip={needs.count ? '4.25rem' : '0rem'}
>
	<div class="min-w-0 scroll-mt-24" bind:this={top}>
		{#if room.incident.mergedInto}
			<Merged into={room.incident.mergedInto} />
		{:else}
			<Situation />
		{/if}
		<!-- Keep past proposals, but close any approval dialog when the incident is merged. -->
		{#key !!room.incident.mergedInto}<Needs />{/key}
		{#if !room.incident.mergedInto}<Actions />{/if}
	</div>
	<div
		class="min-w-0 xl:sticky xl:top-(--above) xl:col-start-2 xl:row-span-2 xl:row-start-1 xl:h-[max(30rem,calc(100dvh-var(--above)-1.5rem))] xl:self-start"
	>
		{#if room.story}<Story />
		{:else if room.storyError}<Problem error={room.storyError} retry={() => room.refresh()} />
		{:else}<Skeleton rows={8} />{/if}
	</div>
	<div class="min-w-0"><Details /></div>
</div>
