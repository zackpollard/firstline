<!--
  An indented list of what hangs off a component, with lines that show what belongs to what. Going
  down it also says what else each one needs, because that can break it too.
-->
<script lang="ts">
	import type { Component } from '#lib/api/index.ts';
	import { listed } from '#lib/format.ts';
	import type { Branch } from './graph.ts';
	import ComponentLine from './ComponentLine.svelte';
	import Self from './Branches.svelte';

	let { branches, label }: { branches: readonly Branch<Component>[]; label?: string } = $props();
</script>

<ul aria-label={label} class="branches">
	{#each branches as branch (branch.component.id)}
		<li class="relative pl-6">
			<div class="flex flex-wrap items-baseline gap-x-3 py-1 pointer-coarse:py-2">
				<ComponentLine component={branch.component} />
				{#if branch.component.critical}<span class="text-sm text-ink-2">Critical</span>{/if}
				{#if branch.also.length}
					<span class="text-sm text-ink-2">also needs {listed(branch.also.map((c) => c.name))}</span>
				{/if}
				{#if branch.repeated}<span class="text-sm text-ink-2">and more, listed above</span>{/if}
			</div>
			{#if branch.children.length}<Self branches={branch.children} />{/if}
		</li>
	{/each}
</ul>

<style>
	/* Each item draws the line down to the next one and the stub to itself. The last has only its corner. */
	li::before,
	li::after {
		content: '';
		position: absolute;
		left: 0.45rem;
		background: var(--line-strong);
	}
	li::before {
		top: 0;
		bottom: 0;
		width: 1px;
	}
	li:last-child::before {
		bottom: auto;
		height: var(--middle);
	}
	li::after {
		top: var(--middle);
		width: 0.65rem;
		height: 1px;
	}
	.branches {
		--middle: 1.05rem;
	}
	@media (pointer: coarse) {
		.branches {
			--middle: 1.3rem;
		}
	}
</style>
