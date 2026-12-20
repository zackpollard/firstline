<!--
  Filters a list by one thing, with how many there are of each. An option without
  any is still there, so the row doesn't jump while things change.
-->
<script lang="ts" generics="V extends string">
	import type { Shape, Tone } from '#lib/words.ts';
	import Glyph from '#lib/ui/Glyph.svelte';
	import { toneMark } from '#lib/ui/tones.ts';

	interface Props {
		value: V;
		/** Names the filter for screen readers: "Filter by status". */
		label: string;
		options: readonly { value: V; label: string; count?: number; mark?: { shape: Shape; tone: Tone } }[];
		onchange?: (value: V) => void;
	}
	let { value = $bindable(), label, options, onchange }: Props = $props();
</script>

<div
	role="group"
	aria-label={label}
	class="-mx-4 flex gap-1.5 overflow-x-auto px-4 [scrollbar-width:none] md:mx-0 md:flex-wrap md:px-0"
>
	{#each options as option (option.value)}
		{const on = $derived(option.value === value)}
		<button
			type="button"
			aria-pressed={on}
			onclick={() => {
				value = option.value;
				onchange?.(value);
			}}
			class={[
				'inline-flex min-h-8.5 shrink-0 items-center gap-2 rounded-full border px-3 font-semibold whitespace-nowrap focus-visible:outline-offset-[-2px] pointer-coarse:min-h-11 pointer-coarse:px-4',
				on ? 'border-ink bg-ink text-ground' : 'border-line-strong hover:bg-hover',
				option.count === 0 && !on && 'border-line text-ink-3'
			]}
		>
			{#if option.mark}<Glyph shape={option.mark.shape} class={on ? '' : toneMark[option.mark.tone]} />{/if}
			{option.label}
			{#if option.count !== undefined}<span class={['figures font-normal', !on && 'text-ink-2']}>{option.count}</span>{/if}
		</button>
	{/each}
</div>
