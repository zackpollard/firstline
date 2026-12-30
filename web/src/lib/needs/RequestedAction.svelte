<!--
  What a pending call would do, in Firstline's own rendering of the stored call: the tool, where, its class,
  every argument, and how the same action went before. A chat and the incident's timeline have the same text,
  and it's what someone says yes to.
-->
<script lang="ts">
	import type { ToolCall } from '#lib/api/index.ts';
	import ActionText from '#lib/parts/ActionText.svelte';
	import { Notice, Status } from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';

	let { call }: { call: Pick<ToolCall, 'approvalAction' | 'class'> } = $props();
</script>

{#if call.approvalAction}
	<ActionText text={call.approvalAction} />
	<p class="mt-2 flex flex-wrap items-baseline gap-x-2 text-sm">
		<Status group="toolClass" value={call.class} /><span class="text-ink-2">{word('toolClass', call.class).means}</span>
	</p>
{:else}
	<Notice tone="warn">Firstline hasn't said what this would run. Reload the page before you decide.</Notice>
{/if}
