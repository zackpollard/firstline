<!--
  Firstline's own text of what somebody says yes to, whole and unchanged. Nothing here adds to it or takes away
  from it.
-->
<script lang="ts">
	import { visible } from '#lib/format.ts';

	let { text }: { text: string } = $props();
	// The first line names the action. The server marks each script line and escapes controls in other arguments.
	const lines = $derived(visible(text).split('\n'));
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
