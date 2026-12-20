<!--
  What a list says when there's nothing in it: what would be here, and how to get it there. When empty
  is good news ("No open incidents"), say so with `tone="ok"`.
-->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import Glyph from './Glyph.svelte';

	interface Props {
		title: string;
		tone?: 'ok' | 'idle';
		/** A button or two. */
		actions?: Snippet;
		children?: Snippet;
	}
	let { title, tone = 'idle', actions, children }: Props = $props();
</script>

<div class="max-w-prose py-8">
	<p class="sign flex items-center gap-2.5 text-xl">
		{#if tone === 'ok'}<Glyph shape="ok" class="text-ok" />{/if}{title}
	</p>
	{#if children}<div class="mt-1.5 text-ink-2">{@render children()}</div>{/if}
	{#if actions}<div class="mt-4 flex flex-wrap gap-2">{@render actions()}</div>{/if}
</div>
