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
	// The first line names the action. The server marks each script line and escapes controls in other arguments.
	const lines = $derived(visible(call.approvalAction ?? '').split('\n'));
	// A script stands apart from what Firstline says around it. The text stays the same, line by line.
	const parts = $derived.by(() => {
		const all: { script: boolean; text: string }[] = [];
		for (const line of lines.slice(1)) {
			const script = line.startsWith('│ ');
			const last = all.at(-1);
			if (last?.script === script) last.text += '\n' + line;
			else all.push({ script, text: line });
		}
		return all;
	});
</script>

{#if call.approvalAction}
	<div class="rounded-md bg-sunken p-3.5">
		<p class="font-mono text-lg font-semibold wrap-anywhere">{lines[0]}</p>
		{#if parts.length}<div
				class="mt-2 space-y-2 border-t border-line pt-2 font-mono text-sm leading-[1.7] wrap-anywhere whitespace-pre-wrap"
			>
				{#each parts as part, i (i)}
					<!-- What wraps in a script stays behind its bar, so that nothing of it looks like Firstline's own words. -->
					<p>
						{#if part.script}{#each part.text.split('\n') as line, n (n)}<span class="block pl-[2ch] -indent-[2ch]">
									{line + '\n'}
								</span>{/each}{:else}{part.text}{/if}
					</p>
				{/each}
			</div>{/if}
	</div>
	<p class="mt-2 flex flex-wrap items-baseline gap-x-2 text-sm">
		<Status group="toolClass" value={call.class} /><span class="text-ink-2">{word('toolClass', call.class).means}</span>
	</p>
{:else}
	<Notice tone="warn">Firstline hasn't said what this would run. Reload the page before you decide.</Notice>
{/if}
