<!-- What somebody agrees to with a plugin. Firstline writes these lines, so none of them is the plugin's own wording. -->
<script lang="ts">
	import type { PluginLine } from '#lib/api/index.ts';
	import { visible } from '#lib/format.ts';
	import { Glyph } from '#lib/ui/index.ts';

	let { lines, narrow = false }: { lines: readonly PluginLine[]; narrow?: boolean } = $props();
</script>

<dl class="divide-y divide-line border-y border-line">
	<!-- Without keys, because two kinds can have the same line. -->
	{#each lines as line, i (i)}
		<div class={['grid grid-cols-1 gap-x-6 py-2.5', !narrow && 'sm:grid-cols-[9rem_1fr]']}>
			<dt class="font-semibold">{line.about}</dt>
			<dd class={['max-w-prose min-w-0 wrap-anywhere', line.warn && 'flex gap-1.5 font-medium']}>
				{#if line.warn}<Glyph shape="warn" class="mt-[0.2em] shrink-0 text-warn" />{/if}{visible(line.text)}
			</dd>
		</div>
	{/each}
</dl>
