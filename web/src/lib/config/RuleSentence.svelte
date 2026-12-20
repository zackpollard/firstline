<!-- A check rule as a sentence, with patterns set apart. -->
<script lang="ts">
	import { names } from '#lib/data/index.ts';
	import type { Source } from '#lib/api/index.ts';
	import { visible } from '#lib/format.ts';
	import { ruleSentence, type RuleValues } from './rules.ts';

	let { rule, sources }: { rule: RuleValues; sources: readonly Source[] } = $props();
	const parts = $derived(
		ruleSentence(rule, {
			source: (id) => sources.find((s) => s.id === id)?.name ?? 'a removed source',
			component: names.component
		})
	);
</script>

{#each parts as part, i (i)}{#if part.code}<code
			class="rounded-sm bg-sunken px-1 py-px font-mono text-[0.9em] wrap-anywhere box-decoration-clone"
		>
			{visible(part.text)}
		</code>{:else if part.strong}<strong class="font-semibold">{part.text}</strong>{:else}{part.text}{/if}{/each}
