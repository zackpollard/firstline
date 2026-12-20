<!-- A few facts about one thing, as labels and values. Values are text or snippets. -->
<script lang="ts" module>
	import type { Snippet } from 'svelte';
	export interface Fact {
		label: string;
		value: string | number | Snippet | null | undefined;
	}
</script>

<script lang="ts">
	interface Props {
		/** Facts without a value are left out. */
		facts: readonly (Fact | false | undefined)[];
		class?: string;
	}
	let { facts, class: classes = '' }: Props = $props();
	const shown = $derived(facts.filter((f): f is Fact => !!f && f.value !== null && f.value !== undefined && f.value !== ''));
</script>

<dl class={['grid grid-cols-[minmax(6rem,auto)_1fr] gap-x-5 gap-y-2', classes]}>
	{#each shown as fact (fact.label)}
		<dt class="text-ink-2">{fact.label}</dt>
		<dd class="min-w-0">
			{#if typeof fact.value === 'function'}{@render fact.value()}{:else}{fact.value}{/if}
		</dd>
	{/each}
</dl>
