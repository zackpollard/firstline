<!-- A command, some configuration or JSON. `visible` escapes are applied, so nothing in it can hide. -->
<script lang="ts">
	import { visible } from '#lib/format.ts';
	import CopyButton from './CopyButton.svelte';

	interface Props {
		code: string;
		/** Names the block for screen readers, and above it when `title` is set. */
		label: string;
		title?: boolean;
		/** Breaks long lines instead of scrolling. */
		wrap?: boolean;
		copy?: boolean;
		class?: string;
	}
	let { code, label, title = false, wrap = false, copy = true, class: classes = '' }: Props = $props();
</script>

<figure class={['relative min-w-0 rounded-md bg-sunken', classes]}>
	{#if title}<figcaption class="px-3.5 pt-2.5 text-sm text-ink-2">{label}</figcaption>{/if}
	<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
	<pre
		tabindex="0"
		role="region"
		aria-label={label}
		class={[
			'overflow-x-auto px-3.5 py-3 font-mono text-[0.8125rem]/[1.55]',
			copy && 'pr-12',
			wrap && 'break-words whitespace-pre-wrap'
		]}>{visible(code)}</pre>
	{#if copy}<CopyButton text={code} label="Copy {label.toLowerCase()}" class="absolute! top-1.5 right-1.5" />{/if}
</figure>
