<!--
  Output from a host or a tool. It's untrusted text, so it's only ever shown as characters. Long
  output starts at the end, where the interesting part usually is, and can be opened up.
-->
<script lang="ts">
	import WrapText from '@lucide/svelte/icons/wrap-text';
	import { plural, visible } from '#lib/format.ts';
	import Button from './Button.svelte';
	import CopyButton from './CopyButton.svelte';
	import IconButton from './IconButton.svelte';

	interface Props {
		text: string;
		/** Names it: "Output of docker_logs on atlas". */
		label: string;
		/** How many lines to show before it's opened up. */
		lines?: number;
		/** Follows the end as more arrives. */
		follow?: boolean;
		error?: boolean;
	}
	let { text, label, lines = 12, follow = false, error = false }: Props = $props();

	let all = $state(false);
	let wrap = $state(true);
	let box = $state<HTMLElement>();

	const split = $derived(visible(withoutColours(text)).replace(/\n$/, '').split('\n'));
	const hidden = $derived(all ? 0 : Math.max(0, split.length - lines));
	const shown = $derived(split.slice(hidden).join('\n'));

	/** Terminal colour codes carry nothing here, and would otherwise show up as escapes. */
	function withoutColours(output: string) {
		return output.replace(/\u001b\[[0-9;]*m/g, '');
	}

	$effect(() => {
		if (follow && shown && box) box.scrollTop = box.scrollHeight;
	});
</script>

<figure class={['relative min-w-0 rounded-md border-l-3 bg-sunken', error ? 'border-bad' : 'border-line-strong']}>
	{#if hidden}
		<Button size="small" look="quiet" class="mt-1 ml-1 text-ink-2" onclick={() => void (all = true)}>
			Show {plural(hidden, 'earlier line')}
		</Button>
	{/if}
	{#if text}
		<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
		<pre
			bind:this={box}
			tabindex="0"
			role={follow ? 'log' : 'region'}
			aria-label={label}
			class={[
				'max-h-[60dvh] overflow-auto px-3.5 py-2.5 pr-20 font-mono text-[0.8125rem]/[1.55]',
				wrap && 'break-words whitespace-pre-wrap'
			]}>{shown}</pre>
		<div class="absolute top-1 right-1 flex bg-sunken">
			<IconButton
				size="small"
				icon={WrapText}
				label={wrap ? 'Keep long lines whole' : 'Wrap long lines'}
				aria-pressed={wrap}
				onclick={() => void (wrap = !wrap)}
			/>
			<CopyButton {text} label="Copy the output" />
		</div>
	{:else}
		<p class="px-3.5 py-2.5 text-ink-2">No output.</p>
	{/if}
</figure>
