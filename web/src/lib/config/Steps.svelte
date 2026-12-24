<!--
  What to do in another tool, step by step, each with what to copy. With `choice` they aren't steps but
  ways to do the same thing. The text comes from setup.ts, never from outside.
-->
<script lang="ts">
	import { CodeBlock, Markdown } from '#lib/ui/index.ts';
	import type { Step } from './setup.ts';

	let { steps, choice = false }: { steps: readonly Step[]; choice?: boolean } = $props();
</script>

<svelte:element this={choice ? 'ul' : 'ol'} class="space-y-5">
	{#each steps as step, i (i)}
		<li class={[!choice && 'grid grid-cols-[1.75rem_minmax(0,1fr)] gap-x-2']}>
			{#if !choice}<span class="sign figures text-xl leading-[1.2] text-ink-2" aria-hidden="true">{i + 1}</span>{/if}
			<div class="min-w-0 space-y-2">
				<Markdown text={step.say} />
				<!-- Scripts keep their lines, because a wrapped one reads like two. A long one scrolls, so the next step stays near. -->
				{#if step.code}<CodeBlock
						code={step.code.text}
						label={step.code.label}
						title
						class="[&>pre]:max-h-64"
						wrap={!step.code.text.includes('\n')}
					/>{/if}
			</div>
		</li>
	{/each}
</svelte:element>
