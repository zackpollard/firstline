<!-- The status shapes. Marks inside them are holes, so they work on any background. -->
<script lang="ts">
	import type { Shape } from '#lib/words.ts';

	interface Props {
		shape: Shape;
		class?: string;
	}
	let { shape, class: classes = '' }: Props = $props();

	const solid: Partial<Record<Shape, string>> = {
		ok: 'M8 1a7 7 0 1 0 0 14A7 7 0 0 0 8 1ZM6.9 11.4 3.7 8.2l1.3-1.3 1.9 1.9 4.1-4.1L12.3 6Z',
		warn: 'M8 .9 15.6 14.5H.4ZM7.1 5.7h1.8v4.4H7.1Zm0 5.4h1.8v1.8H7.1Z',
		stop: 'M4.9.7h6.2l4.2 4.2v6.2l-4.2 4.2H4.9L.7 11.1V4.9ZM3.9 6.9v2.2h8.2V6.9Z',
		works: 'M8 .2 15.8 8 8 15.8.2 8ZM8 4.9 4.9 8 8 11.1 11.1 8Z',
		hold: 'M8 1a7 7 0 1 0 0 14A7 7 0 0 0 8 1ZM5.4 5h1.8v6H5.4Zm3.4 0h1.8v6H8.8Z',
		cross: 'M3.6 1.9 8 6.3l4.4-4.4 1.7 1.7L9.7 8l4.4 4.4-1.7 1.7L8 9.7l-4.4 4.4-1.7-1.7L6.3 8 1.9 3.6Z',
		dash: 'M2.5 6.9h11v2.2h-11Z',
		flag: 'M2 1h2.1v.8H15l-3 3.9 3 3.9H4.1V15H2Z'
	};

	const pie: Partial<Record<Shape, string>> = {
		step1: 'M8 8V4a4 4 0 0 1 4 4Z',
		step2: 'M8 8V4a4 4 0 0 1 0 8Z',
		step3: 'M8 8V4a4 4 0 1 1-4 4Z'
	};

	const bars = $derived(shape === 'bars1' ? 1 : shape === 'bars2' ? 2 : shape === 'bars3' ? 3 : 0);
</script>

<svg viewBox="0 0 16 16" class={['inline-block size-[1em] shrink-0', classes]} fill="currentColor" aria-hidden="true">
	{#if solid[shape]}
		<path fill-rule="evenodd" d={solid[shape]} />
	{:else if bars}
		<path d="M1 10h3.6v5H1Z" />
		<path d="M6.2 6h3.6v9H6.2Z" opacity={bars >= 2 ? 1 : 0.28} />
		<path d="M11.4 1H15v14h-3.6Z" opacity={bars >= 3 ? 1 : 0.28} />
	{:else if shape === 'unknown'}
		<circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" stroke-width="2" stroke-dasharray="3.2 1.51" />
	{:else if shape === 'live'}
		<circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" stroke-width="2" />
		<circle cx="8" cy="8" r="3" class="animate-[beat_1.6s_ease-in-out_infinite]" />
	{:else}
		<circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" stroke-width="2" />
		{#if pie[shape]}<path d={pie[shape]} />{/if}
	{/if}
</svg>
