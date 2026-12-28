<!-- Everything that happened, in order and live, with the composer underneath. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import { needs } from '#lib/needs/needs.svelte.ts';
	import { dayName, plural } from '#lib/format.ts';
	import { Button, Empty, Notice } from '#lib/ui/index.ts';
	import { moreBeside } from '#lib/ui/more-beside.ts';
	import type { Update } from '#lib/api/index.ts';
	import Composer from './Composer.svelte';
	import { Follow } from './follow.svelte.ts';
	import PublicUpdate from './PublicUpdate.svelte';
	import { useRoom } from './room.svelte.ts';
	import { byDay, shows, type StoryFilter } from './story.ts';
	import StoryItem from './StoryItem.svelte';

	const room = useRoom();
	const follow = new Follow();

	const filters: { value: StoryFilter; label: string; empty: string }[] = [
		{ value: 'all', label: 'Everything', empty: 'Nothing has happened yet.' },
		{
			value: 'actions',
			label: 'Actions',
			empty: 'Nobody has run anything yet. What the responder looks at or changes shows up here.'
		},
		{
			value: 'conversation',
			label: 'Conversation',
			get empty() {
				return room.incident.mergedInto
					? 'Nobody has said anything yet.'
					: 'Nobody has said anything yet. Write to the responder, or leave a note for the others.';
			}
		},
		{ value: 'public', label: 'Public', empty: 'Nothing was posted for people outside.' }
	];
	let filter = $state<StoryFilter>('all');

	const PAGE = 60;
	let most = $state(PAGE);
	const matching = $derived((room.story ?? []).filter((item) => shows(item, filter)));
	const shown = $derived(matching.slice(-most));
	const earlier = $derived(matching.length - shown.length);
	const today = new Date().toDateString();

	let seen: { filter: StoryFilter; count: number } | undefined;
	$effect.pre(() => {
		const count = matching.length;
		if (seen?.filter === filter) untrack(() => follow.arrived(count - seen!.count));
		seen = { filter, count };
	});

	function choose(next: StoryFilter) {
		filter = next;
		most = PAGE;
		follow.unseen = 0;
		requestAnimationFrame(() => follow.near || follow.toEnd(false));
	}

	let list = $state<HTMLElement>();
	const showEarlier = () => follow.keeping(list?.querySelector('[data-item]') ?? null, () => (most += PAGE));

	let writing = $state<{ update?: Update }>();
</script>

<section aria-labelledby="story-title" class="flex h-full min-h-0 flex-col border-t-2 border-ink">
	<header class="flex flex-wrap items-center justify-between gap-x-5 gap-y-1 border-b border-line pt-2">
		<h2 id="story-title" class="pb-1 text-xl">What happened</h2>
		<div
			{@attach moreBeside}
			role="group"
			aria-label="Show"
			class="fade-more -mb-px flex gap-4 overflow-x-auto [scrollbar-width:none]"
		>
			{#each filters as { value, label } (value)}
				<button
					type="button"
					aria-pressed={filter === value}
					onclick={() => choose(value)}
					class="min-h-9.5 border-b-3 border-transparent font-semibold whitespace-nowrap text-ink-2 hover:text-ink focus-visible:outline-offset-[-3px] aria-pressed:border-ink aria-pressed:text-ink pointer-coarse:min-h-12"
				>
					{label}
				</button>
			{/each}
		</div>
	</header>

	{#if room.storyError}
		<Notice tone="warn" class="mt-3">
			This may be out of date. {room.storyError.message}
			{#snippet actions()}<Button size="small" onclick={() => room.refresh()}>Try again</Button>{/snippet}
		</Notice>
	{/if}

	<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
	<div
		{@attach follow.scroller}
		onclickcapture={follow.hold}
		bind:this={list}
		role="log"
		aria-label="Story of incident {room.incident.number}"
		aria-live="off"
		tabindex="0"
		class="relative min-h-0 flex-1 pr-1 focus-visible:outline-offset-[-3px] xl:overflow-y-auto xl:overscroll-contain xl:pr-3"
	>
		<div {@attach follow.content} class="relative">
			{#if earlier}
				<div class="pt-3">
					<Button size="small" onclick={showEarlier}>
						Show {plural(Math.min(PAGE, earlier), 'earlier entry', 'earlier entries')}
					</Button>
				</div>
			{/if}
			{#each byDay(shown) as { day, at, items }, d (day)}
				{#if d > 0 || day !== today}
					<h3 class="mt-5 mb-1 border-b border-line pb-1 text-base text-ink-2">
						{dayName(at)}
					</h3>
				{/if}
				<ol class="py-2">
					{#each items as item, i (item.id)}
						<StoryItem {item} before={items[i - 1]} oncorrect={(update) => (writing = { update })} />
					{/each}
				</ol>
			{:else}
				<Empty title={filters.find((f) => f.value === filter)!.empty} />
			{/each}
			<!-- Reading within its height of the end still counts as being at the end. -->
			<div {@attach follow.marker} class="pointer-events-none absolute bottom-0 h-20 w-px" aria-hidden="true"></div>
		</div>
		<div
			class={[
				// Its room is after the story on phones, so that it can't rise above the first entry and cover the filters.
				'pointer-events-none sticky z-10 flex h-11 items-end justify-center max-xl:-mb-11 xl:bottom-3 xl:-mt-11',
				needs.count
					? 'max-xl:bottom-[calc(var(--strip)+0.75rem)] max-md:bottom-[calc(var(--bottom-bar)+var(--strip)+0.75rem)]'
					: 'max-xl:bottom-3 max-md:bottom-[calc(var(--bottom-bar)+0.75rem)]'
			]}
		>
			{#if !follow.near && matching.length}
				<button
					type="button"
					onclick={() => follow.toEnd()}
					class="pointer-events-auto flex min-h-9 items-center gap-1.5 rounded-full bg-ink px-4 font-semibold text-ground shadow-over motion-safe:animate-[rise_.15s_var(--ease-out)] pointer-coarse:min-h-11"
				>
					<ArrowDown class="size-4" />{follow.unseen ? `${follow.unseen} new` : 'Latest'}
				</button>
			{/if}
		</div>
	</div>

	{#if !room.incident.mergedInto}<Composer onpublic={() => (writing = {})} onsent={() => follow.toEnd()} />{/if}
</section>

{#if writing && !room.incident.mergedInto}<PublicUpdate update={writing.update} onclose={() => (writing = undefined)} />{/if}
