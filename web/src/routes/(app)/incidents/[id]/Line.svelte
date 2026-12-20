<!-- One line of the story, with more under it when it's pressed. -->
<script lang="ts">
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import type { Snippet } from 'svelte';

	interface Props {
		/** A shape or icon for the kind of thing it is. */
		mark: Snippet;
		children: Snippet;
		/** What pressing the line shows. Without it the line is only text. */
		more?: Snippet | undefined;
	}
	let { mark, children, more }: Props = $props();
	let open = $state(false);
	const id = $props.id();
</script>

{#snippet line()}
	<span class="flex h-[1.5em] shrink-0 items-center text-ink-3">{@render mark()}</span>
	<span class="min-w-0 flex-1">{@render children()}</span>
{/snippet}

{#if more}
	<button
		type="button"
		aria-expanded={open}
		aria-controls={open ? id : undefined}
		onclick={() => (open = !open)}
		class="group -mx-1.5 flex w-[calc(100%+0.75rem)] items-start gap-2 rounded-sm px-1.5 text-left hover:bg-hover pointer-coarse:py-1.5"
	>
		{@render line()}
		<ChevronRight class={['mt-[0.25em] size-4 shrink-0 text-ink-3 transition-transform', open && 'rotate-90'].join(' ')} />
	</button>
	{#if open}<div {id} class="mt-1.5 mb-2 space-y-3 border-l border-line-strong pl-3.5 ml-[0.45rem]">{@render more()}</div>{/if}
{:else}
	<div class="flex items-start gap-2">{@render line()}</div>
{/if}
