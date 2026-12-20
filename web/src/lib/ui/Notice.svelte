<!-- A message in the page, with a bar and a shape in its tone. For things that stay true, not for events; those are toasts. -->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import type { Shape, Tone } from '#lib/words.ts';
	import Glyph from './Glyph.svelte';
	import { toneMark } from './tones.ts';

	interface Props {
		tone?: Tone;
		title?: string;
		/** Announces it when it appears. */
		live?: boolean;
		actions?: Snippet;
		class?: string;
		children?: Snippet;
	}
	let { tone = 'work', title, live = false, actions, class: classes = '', children }: Props = $props();

	const shapes: Record<Tone, Shape> = { ok: 'ok', warn: 'warn', bad: 'stop', work: 'works', idle: 'dash', call: 'flag' };
	const bars: Record<Tone, string> = {
		ok: 'border-ok',
		warn: 'border-warn',
		bad: 'border-bad',
		work: 'border-work',
		idle: 'border-idle',
		call: 'border-call'
	};
</script>

<div role={live ? 'alert' : undefined} class={['flex gap-3 border-l-4 bg-surface py-3 pr-4 pl-3.5', bars[tone], classes]}>
	<Glyph shape={shapes[tone]} class={`mt-[0.28em] ${toneMark[tone]}`} />
	<div class="min-w-0 flex-1">
		{#if title}<p class="font-semibold">{title}</p>{/if}
		<div class={title ? 'text-ink-2' : ''}>{@render children?.()}</div>
		{#if actions}<div class="mt-3 flex flex-wrap gap-2">{@render actions()}</div>{/if}
	</div>
</div>
