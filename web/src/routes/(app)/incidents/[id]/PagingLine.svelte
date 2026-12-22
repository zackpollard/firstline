<!-- One attempt to reach people: who, through what, and whether it got there. -->
<script lang="ts">
	import PhoneCall from '@lucide/svelte/icons/phone-call';
	import type { Page, PageDelivery } from '#lib/api/index.ts';
	import { nameOf } from '#lib/config/catalog.ts';
	import { names } from '#lib/data/index.ts';
	import { listed, visible } from '#lib/format.ts';
	import { outcomeOf, retrying } from '#lib/needs/reach.ts';
	import { Status, Time } from '#lib/ui/index.ts';
	import Line from './Line.svelte';

	let { page, deliveries }: { page: Page; deliveries: PageDelivery[] } = $props();
	const people = $derived([...new Set(deliveries.map((d) => d.userId))].map(names.user));
	const failed = $derived(deliveries.filter((d) => d.status === 'failed'));
	const outcome = $derived(outcomeOf(deliveries));
</script>

{#snippet mark()}<PhoneCall class={['size-[1em]', failed.length === deliveries.length && 'text-bad'].join(' ')} />{/snippet}
{#snippet more()}
	<ul class="space-y-1.5">
		{#each deliveries as delivery (delivery.id)}
			<li class="flex flex-wrap items-baseline gap-x-3">
				<Status group="deliveryStatus" value={delivery.status} />
				<span>{names.user(delivery.userId)}, {nameOf('channels', delivery.channelKind)}</span>
				{#if delivery.ackedAt}<Time at={delivery.ackedAt} class="text-ink-2" />{/if}
				{#if retrying(delivery) && delivery.nextAttemptAt}<span class="text-ink-2">
						tries again <Time at={delivery.nextAttemptAt} />
					</span>{/if}
				{#if delivery.error}<span class="basis-full text-ink-2">
						{visible(delivery.error)}{delivery.status === 'failed' ? ". It isn't sent again." : ''}
					</span>{/if}
			</li>
		{/each}
	</ul>
	{#if page.round || deliveries[0]!.round}<p class="text-sm text-ink-2">
			Round {deliveries[0]!.round + 1} of trying everyone.
		</p>{/if}
{/snippet}

<Line {mark} {more}>
	Paged {listed(people, 4)}
	<span class="text-ink-2">
		{page.urgency === 'urgent' ? 'urgently, ' : ''}by {listed(
			[...new Set(deliveries.map((d) => nameOf('channels', d.channelKind)))],
			4
		)}
	</span>
	{#if outcome}<span class={['block', failed.length ? 'text-bad-text' : 'text-ink-2']}>{outcome}</span>{/if}
</Line>
