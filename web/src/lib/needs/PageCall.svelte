<!-- A page that nobody has acknowledged. When it reached nobody either, that's said first, because then nobody is coming. -->
<script lang="ts">
	import { api, call, type Page } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { shared } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { Button, Notice, Status, Time, toast } from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';
	import { settled } from './collect.ts';
	import { deliveriesOf, reachUnknown } from './needs.svelte.ts';
	import { reachNews } from './reach.ts';

	interface Props {
		page: Page;
		/** IDs of questions and approvals shown beside it, which it needn't repeat. */
		beside?: string[];
		onacknowledged?: () => void;
	}
	let { page, beside = [], onacknowledged }: Props = $props();
	const news = $derived(reachNews(page, deliveriesOf(page), slowClock.now));
	const reasons = $derived(page.reasons.filter((reason) => !reason.refId || !beside.includes(reason.refId)));

	/** Every reason counts here, also the ones that are shown beside the page. */
	const done = $derived(page.reasons.length > 0 && page.reasons.every((reason) => settled(reason, shared.waiting.data)));

	async function acknowledge() {
		await call(api.POST('/api/v1/pages/{id}/ack', { params: { path: { id: page.id } } }));
		toast.ok("You've got it. Paging has stopped.");
		onacknowledged?.();
		await shared.waiting.refresh();
	}
</script>

<article aria-label="Page: {page.title}">
	<p class="flex flex-wrap items-center gap-x-3 gap-y-1">
		<Status group="pageStatus" value={page.status} />
		<span class="text-ink-2">
			{#if page.status === 'held' && page.nextAt}until <Time at={page.nextAt} as="full" />, when someone is in hours
			{:else}<Time at={page.createdAt} as="lasting" />{#if page.nextAt}, next person <Time at={page.nextAt} />{/if}{/if}
		</span>
	</p>
	{#if news && page.status !== 'held'}
		<Notice tone="bad" title={news.says} class="mt-3">{news.why}</Notice>
	{:else if reachUnknown(page)}
		<p class="mt-2 text-ink-2">It didn't load whether this reached anyone. Firstline keeps trying to find out.</p>
	{/if}
	<ul class="mt-2 space-y-1">
		{#each reasons as reason (`${reason.kind} ${reason.at}`)}
			{const over = $derived(settled(reason, shared.waiting.data))}
			<li class={['break-words whitespace-pre-line', over && 'text-ink-2']}>
				<span class="font-semibold">{word('pageReason', reason.kind).label}{over ? ', dealt with already' : ''}:</span>
				{visible(over ? (reason.text.split('\n')[0] ?? '') : reason.text)}
			</li>
		{/each}
	</ul>
	{#if done}
		<p class="mt-2">Nothing in it is left to do. Say that you've got it, so nobody is paged for it.</p>
	{/if}
	<div class="mt-3.5 flex flex-wrap items-center gap-x-4 gap-y-2">
		<Button look="call" needs="responder" onclick={acknowledge}>I've got it</Button>
		<span class="text-sm text-ink-2">
			{page.status === 'exhausted'
				? "Nobody is paged again, and the responder knows you're here."
				: "Stops the paging, and tells the responder you're here."}
		</span>
	</div>
</article>
