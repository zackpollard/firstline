<!-- A policy rule as a sentence, with patterns and names set apart. -->
<script lang="ts">
	import { names, shared } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { ruleSentence, type RuleDraft } from './rules.ts';

	let { rule }: { rule: RuleDraft } = $props();
	const bySlug = (slug: string) => {
		const found = shared.components.data?.find((c) => c.slug === slug);
		return found ? names.component(found.id) : slug;
	};
</script>

{#each ruleSentence(rule, bySlug) as part, i (i)}{#if part.code}<code
			class="rounded-sm bg-sunken px-1 py-px font-mono text-[0.9em] wrap-anywhere box-decoration-clone"
		>
			{visible(part.text)}
		</code>{:else}{part.text}{/if}{/each}
