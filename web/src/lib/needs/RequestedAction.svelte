<!--
  What a pending call would do, in Firstline's own rendering of the stored call: the tool, where, its class,
  every argument, and how the same action went before. A chat and the incident's timeline have the same text.
  Nothing here adds to it or takes away from it, because this is what someone says yes to.
-->
<script lang="ts">
	import type { ToolCall } from '#lib/api/index.ts';
	import { visible } from '#lib/format.ts';
	import { Notice, Status } from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';

	let { call }: { call: Pick<ToolCall, 'approvalAction' | 'class'> } = $props();
	// The first line names the action. Line breaks inside an argument are written out, so they can't fake another one.
	const lines = $derived(visible(call.approvalAction ?? '').split('\n'));
</script>

{#if call.approvalAction}
	<div class="rounded-md bg-sunken p-3.5">
		<p class="font-mono text-lg font-semibold break-words">{lines[0]}</p>
		{#if lines.length > 1}<p
				class="mt-2 border-t border-line pt-2 font-mono text-sm leading-[1.7] break-words whitespace-pre-wrap"
			>
				{lines.slice(1).join('\n')}
			</p>{/if}
	</div>
	<p class="mt-2 flex flex-wrap items-baseline gap-x-2 text-sm">
		<Status group="toolClass" value={call.class} /><span class="text-ink-2">{word('toolClass', call.class).means}</span>
	</p>
{:else}
	<Notice tone="warn">Firstline hasn't said what this would run. Reload the page before you decide.</Notice>
{/if}
