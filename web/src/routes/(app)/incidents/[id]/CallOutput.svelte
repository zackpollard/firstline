<!--
  What a call gave back. The room only has the first part of a long output, so the rest is loaded once
  someone opens it. Until then, and if that fails, the first part is better than nothing.
-->
<script lang="ts">
	import { api, call as request, type RoomToolCall } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { Button, LogBlock } from '#lib/ui/index.ts';

	let { call }: { call: RoomToolCall } = $props();
	const id = $derived(call.id);
	const cut = $derived(call.outputCut === true);

	const whole = resource(async (signal) =>
		cut ? (await request(api.GET('/api/v1/toolcalls/{id}', { params: { path: { id } }, signal }))).output : undefined
	);
</script>

<div class={[call.tool === 'repo_show' && 'max-sm:[&_pre]:pt-10 max-sm:[&_pre]:pr-3 max-sm:[&_pre]:text-xs']}>
	<LogBlock
		text={whole.data ?? call.output}
		label="Output of {call.tool}"
		lines={call.tool === 'repo_show' ? Infinity : 20}
		error={call.isError || call.status === 'failed'}
	/>
	{#if cut && whole.data === undefined}
		<div class="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-ink-2" role="status">
			{#if whole.error}
				<p>This is only the beginning. The rest didn't load: {whole.error.message}</p>
				<Button size="small" onclick={() => whole.refresh()}>Try again</Button>
			{:else}<p>This is only the beginning. Loading the rest…</p>{/if}
		</div>
	{/if}
</div>
