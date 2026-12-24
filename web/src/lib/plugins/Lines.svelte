<!-- What somebody agrees to with a plugin. Firstline writes these lines, so none of them is the plugin's own wording. -->
<script lang="ts">
	import type { PluginLine } from '#lib/api/index.ts';
	import { visible } from '#lib/format.ts';

	let { lines, narrow = false }: { lines: readonly PluginLine[]; narrow?: boolean } = $props();
</script>

<dl class="divide-y divide-line border-y border-line">
	{#each lines as line (line.about + line.text)}
		<div class={['grid grid-cols-1 gap-x-6 py-2.5', !narrow && 'sm:grid-cols-[9rem_1fr]']}>
			<dt class="font-semibold">{line.about}</dt>
			<dd class="max-w-prose min-w-0 wrap-anywhere">{visible(line.text)}</dd>
		</div>
	{/each}
</dl>
