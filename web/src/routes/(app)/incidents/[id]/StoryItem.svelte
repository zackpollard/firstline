<!-- One entry of the story. What people read in full stands out; what they can skip is one line. -->
<script lang="ts">
	import Globe from '@lucide/svelte/icons/globe';
	import Lock from '@lucide/svelte/icons/lock';
	import type { Incident, TimelineEntry, Update } from '#lib/api/index.ts';
	import { names } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { Button, Markdown, Status, Time, Who } from '#lib/ui/index.ts';
	import { publicStatus } from '#lib/room/public.ts';
	import { word } from '#lib/words.ts';
	import By from './By.svelte';
	import CallLine from './CallLine.svelte';
	import EventLine from './EventLine.svelte';
	import PagingLine from './PagingLine.svelte';
	import { useRoom } from './room.svelte.ts';
	import { together, type StoryItem } from './story.ts';
	import ToldLine from './ToldLine.svelte';

	interface Props {
		item: StoryItem;
		/** The entry above, so a name isn't repeated for every sentence. */
		before: StoryItem | undefined;
		oncorrect: (update: Update) => void;
	}
	let { item, before, oncorrect }: Props = $props();
	const room = useRoom();

	const goesOn = $derived(
		item.kind === 'said' && before?.kind === 'said' && Date.parse(item.at) - Date.parse(before.at) < 5 * 60_000
	);
	const roomy = $derived(!['event', 'call', 'asked', 'paging', 'told'].includes(item.kind));
	/** The responder gives its notes a title, such as "The disk is full". People's are only called "Note". */
	const headed = (entry: TimelineEntry) => !['Note', 'Internal note'].includes(entry.title);
	const person = (id: string) => (id ? names.user(id) : 'Someone');
</script>

<li data-item class={['grid grid-cols-[3rem_minmax(0,1fr)] gap-x-2.5', roomy ? (goesOn ? 'py-1' : 'py-2.5') : 'py-1']}>
	<Time at={item.at} as="clock" class="pt-[0.2em] text-sm text-ink-3" />
	<div class="min-w-0">
		{#if item.kind === 'said'}
			{#if !goesOn}<p class="font-semibold text-work-text">The responder</p>{/if}
			<Markdown text={item.message.body} />
		{:else if item.kind === 'person'}
			<div class="border-l-4 border-ink bg-surface py-2 pr-3 pl-3.5">
				<p class="text-sm">
					<span class="font-semibold">{person(item.message.authorId)}</span> <span class="text-ink-2">to the responder</span>
				</p>
				<p class="mt-0.5 whitespace-pre-wrap">{item.message.body}</p>
				{#if !item.message.deliveredAt && !room.resolved}<p class="mt-1 text-sm text-ink-2">Not read yet.</p>{/if}
			</div>
		{:else if item.kind === 'note'}
			<div class="border border-dashed border-line-strong px-3.5 py-2">
				<p class="flex flex-wrap items-center gap-x-1.5 text-sm">
					<Lock class="size-3.5 text-ink-2" /><span class="font-semibold"><Who actor={item.entry.actor} /></span>
					<span class="text-ink-2">noted, for people signed in here</span>
				</p>
				{#if headed(item.entry)}<p class="mt-0.5 font-semibold">{visible(item.entry.title)}</p>{/if}
				{#if item.entry.body}<Markdown text={item.entry.body} class="mt-0.5" />{/if}
			</div>
		{:else if item.kind === 'question'}
			<p class="font-semibold text-work-text">The responder asked</p>
			<Markdown text={item.question.body} />
			{#if item.question.status === 'open' && !room.incident.mergedInto}
				<p class="mt-1 flex flex-wrap items-center gap-x-3">
					{#if item.question.quiet}<span class="text-ink-2">It can wait until you have time.</span><a href="#later" class="link">
							Answer it
						</a>
					{:else}<Status group="questionStatus" value="open" /><a href="#needs" class="link">Answer it</a>{/if}
				</p>
			{:else if item.question.status === 'withdrawn'}
				<p class="mt-1">
					<Status group="questionStatus" value="withdrawn" />
					{#if room.incident.mergedInto && item.question.answeredAt && room.incident.resolvedAt && together(item.question.answeredAt, room.incident.resolvedAt)}
						when this was merged into #{room.incident.mergedInto.number}.
					{/if}
				</p>
			{/if}
		{:else if item.kind === 'answer'}
			<div class="border-l-4 border-ink bg-surface py-2 pr-3 pl-3.5">
				<p class="text-sm">
					<span class="font-semibold">{person(item.question.answeredBy)}</span>
					<span class="text-ink-2">
						answered{#if item.question.answeredVia}
							through {item.question.answeredVia}{/if}
					</span>
				</p>
				<p class="mt-0.5 line-clamp-1 text-sm text-ink-2">{visible(item.question.body)}</p>
				<p class="mt-0.5 whitespace-pre-wrap">{item.question.answer}</p>
			</div>
		{:else if item.kind === 'update'}
			<article class="border-2 border-ink bg-surface">
				<div class="flex flex-wrap items-stretch justify-between gap-x-3">
					<p class="cut-end flex items-center gap-1.5 bg-ink py-1 pr-7 pl-3 text-sm font-semibold text-ground [--cut:1.75rem]">
						<Globe class="size-3.5" />Public
					</p>
					<p class="px-3 py-1 text-sm text-ink-2">
						by <By actor={item.update.actor} />{#if item.update.editedAt}, corrected <Time at={item.update.editedAt} />{/if}
					</p>
				</div>
				<div class="px-3.5 pt-1.5 pb-3">
					<p class="font-semibold">{word('incidentStatus', publicStatus(item.update.status as Incident['status'])).label}</p>
					<Markdown text={item.update.body} />
					{#if room.incident.public && !room.incident.mergedInto}
						<Button
							size="small"
							look="quiet"
							needs="responder"
							class="mt-1 -ml-2.5 text-ink-2"
							onclick={() => oncorrect(item.update)}
						>
							Correct it
						</Button>
					{/if}
				</div>
			</article>
		{:else if item.kind === 'event'}<EventLine entry={item.entry} />
		{:else if item.kind === 'call'}<CallLine call={item.call} record={item.record} />
		{:else if item.kind === 'asked'}<CallLine call={item.call} record={item.record} asked />
		{:else if item.kind === 'paging'}<PagingLine page={item.page} deliveries={item.deliveries} />
		{:else if item.kind === 'told'}<ToldLine message={item.message} />{/if}
	</div>
</li>
