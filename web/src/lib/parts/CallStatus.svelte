<!-- How a tool call ended. Beyond the status it says when it may have run, which is what matters before running it again. -->
<script lang="ts">
	import type { ToolCall } from '#lib/api/index.ts';
	import { ending } from '#lib/room/calls.ts';
	import { Glyph } from '#lib/ui/index.ts';
	import { toneMark, toneText } from '#lib/ui/tones.ts';

	let { call }: { call: ToolCall } = $props();
	const it = $derived(ending(call));
</script>

<span title={it.means} class={['inline-flex items-baseline gap-[0.45em] font-medium', toneText[it.tone]]}>
	<Glyph shape={it.shape} class="translate-y-[0.1em] {toneMark[it.tone]}" />{it.label}
</span>
