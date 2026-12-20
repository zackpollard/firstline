<!-- A titled part of a page, under a heavy rule. This is how pages are divided, instead of with cards. -->
<script lang="ts">
	import type { Snippet } from 'svelte';

	interface Props {
		title: string;
		/** A number beside the title, such as how many there are. */
		count?: number | undefined;
		help?: string;
		actions?: Snippet;
		class?: string;
		children: Snippet;
	}
	let { title, count, help, actions, class: classes = '', children }: Props = $props();
	const id = $props.id();
</script>

<section aria-labelledby={id} class={['min-w-0', classes]}>
	<header class="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 border-t-2 border-ink pt-3 pb-3 md:flex-nowrap">
		<div class="min-w-0">
			<h2 {id} class="text-xl">
				{title}{#if count !== undefined}<span class="figures ml-2 text-ink-3">{count}</span>{/if}
			</h2>
			{#if help}<p class="mt-1 max-w-prose text-ink-2">{help}</p>{/if}
		</div>
		{#if actions}<div class="flex flex-wrap items-center gap-2 md:shrink-0">{@render actions()}</div>{/if}
	</header>
	{@render children()}
</section>
