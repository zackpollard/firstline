<!-- Monitors the way a config file has them, ready to paste. -->
<script lang="ts">
	import { api, call } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { CodeBlock, Loadable } from '#lib/ui/index.ts';

	let { ids }: { ids?: string[] | undefined } = $props();
	const config = resource((signal) =>
		call(api.GET('/api/v1/monitors/config', { params: { query: ids ? { id: ids } : {} }, signal }))
	);
</script>

<p class="mb-5 max-w-prose">
	Paste this into a file in your config folder. {ids
		? 'The monitor stays as it is, with its history'
		: 'The monitors stay as they are, with their history'}. From then on the file decides, and nothing about {ids ? 'it' : 'them'} can
	be changed here.
</p>
<Loadable from={config}>
	{#snippet children({ text })}<CodeBlock code={text} label="Config file" title />{/snippet}
</Loadable>
