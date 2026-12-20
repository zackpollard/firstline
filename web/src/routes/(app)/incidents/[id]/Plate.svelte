<!-- One fact about the incident that can be changed: pressing it opens the dialog that does. -->
<script lang="ts">
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import type { Snippet } from 'svelte';
	import { session } from '#lib/session.svelte.ts';

	interface Props {
		label: string;
		/** What pressing it does: "Change the severity". */
		does: string;
		onclick: () => void;
		/** Only shows the fact, such as after the incident is over. */
		fixed?: boolean;
		/** How the label takes less room on phones: left out where the value speaks for itself, or on the same line. */
		narrow: 'hide' | 'inline';
		class?: string;
		children: Snippet;
	}
	let { label, does, onclick, fixed = false, narrow, class: classes = '', children }: Props = $props();
	const still = $derived(fixed || !session.can('responder'));
</script>

{#snippet content()}
	<span class={['block text-sm text-ink-2', narrow === 'hide' ? 'max-sm:sr-only' : 'max-sm:text-base']}>{label}</span>
	<span class="flex flex-1 items-center justify-between gap-1.5 font-semibold sm:mt-0.5">
		<span class="min-w-0 truncate">{@render children()}</span>
		{#if !still}<ChevronDown class="size-4 shrink-0 text-ink-2" />{/if}
	</span>
{/snippet}

{#if still}
	<div class={['min-w-0 px-3 py-2 max-sm:flex max-sm:min-h-11 max-sm:items-center max-sm:gap-2', classes]}>
		{@render content()}
	</div>
{:else}
	<button
		type="button"
		{onclick}
		aria-haspopup="dialog"
		class={[
			'min-w-0 px-3 py-2 text-left max-sm:flex max-sm:min-h-11 max-sm:items-center max-sm:gap-2 hover:bg-hover focus-visible:relative focus-visible:z-10',
			classes
		]}
	>
		{@render content()}<span class="sr-only">. {does}</span>
	</button>
{/if}
