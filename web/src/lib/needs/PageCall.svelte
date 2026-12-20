<!-- A page that nobody has acknowledged. -->
<script lang="ts">
	import { api, call, type Page } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { Button, Status, Time, toast } from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';

	interface Props {
		page: Page;
		/** IDs of questions and approvals shown beside it, which it needn't repeat. */
		beside?: string[];
		onacknowledged?: () => void;
	}
	let { page, beside = [], onacknowledged }: Props = $props();
	const reasons = $derived(page.reasons.filter((reason) => !reason.refId || !beside.includes(reason.refId)));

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
	<ul class="mt-2 space-y-1">
		{#each reasons as reason (`${reason.kind} ${reason.at}`)}
			<li><span class="font-semibold">{word('pageReason', reason.kind).label}:</span> {visible(reason.text)}</li>
		{/each}
	</ul>
	<div class="mt-3.5 flex flex-wrap items-center gap-x-4 gap-y-2">
		<Button look="call" needs="responder" onclick={acknowledge}>I've got it</Button>
		<span class="text-sm text-ink-2">Stops the paging, and tells the responder you're here.</span>
	</div>
</article>
