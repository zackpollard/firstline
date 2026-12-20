<script lang="ts">
	import type { Component } from '#lib/api/index.ts';
	import Branches from '#lib/config/Branches.svelte';
	import Chips from '#lib/config/Chips.svelte';
	import ComponentLine from '#lib/config/ComponentLine.svelte';
	import { outline, type Direction } from '#lib/config/graph.ts';
	import { shared } from '#lib/data/index.ts';
	import { Empty, Loadable, PageTitle, Section } from '#lib/ui/index.ts';

	let way = $state<Direction>('breaks');

	const says: Record<Direction, { count: (n: number) => string; help: string }> = {
		breaks: {
			count: (n) => (n === 1 ? 'goes down with it' : 'go down with it'),
			help: 'Starts at what needs nothing else. Everything indented under something stops working when that does.'
		},
		needs: {
			count: (n) => (n === 1 ? 'has to work for it' : 'have to work for it'),
			help: 'Starts at what nothing else needs. Everything indented under something has to work for it to work.'
		}
	};
</script>

<PageTitle title="What needs what · Components" />

<Loadable from={shared.components} rows={10}>
	{#snippet children(components: Component[])}
		{const { roots, alone } = $derived(outline(components, way))}
		{#if roots.length}
			<Chips
				bind:value={way}
				label="Direction"
				options={[
					{ value: 'breaks', label: 'If this goes down' },
					{ value: 'needs', label: 'What this needs' }
				]}
			/>
			<p class="mt-4 mb-6 max-w-prose text-ink-2">{says[way].help}</p>
			<ul class="grid grid-cols-1 items-start gap-x-12 gap-y-8 lg:grid-cols-2">
				{#each roots as root (root.component.id)}
					<li class="min-w-0 border-t-2 border-ink pt-3">
						<div class="flex items-start justify-between gap-4">
							<ComponentLine component={root.component} class="sign text-xl" />
							<p class="flex shrink-0 items-baseline gap-2 text-ink-2">
								<span class="sign figures text-3xl text-ink">{root.count}</span>{says[way].count(root.count)}
							</p>
						</div>
						{#if root.component.description}<p class="text-sm text-ink-2">{root.component.description}</p>{/if}
						<div class="mt-1.5"><Branches branches={root.branches} label="Under {root.component.name}" /></div>
					</li>
				{/each}
			</ul>
		{:else}
			<Empty title="Nothing needs anything yet">
				Edit a component and choose what it needs, such as the host it runs on. Then one incident covers everything that goes down
				with that host, instead of one for each.
			</Empty>
		{/if}
		{#if roots.length && alone.length}
			<Section title="On their own" count={alone.length} help="Nothing needs them, and they need nothing here." class="mt-10">
				<ul class="flex flex-wrap gap-x-8 gap-y-2 border-t border-line pt-3">
					{#each alone as component (component.id)}<li><ComponentLine {component} /></li>{/each}
				</ul>
			</Section>
		{/if}
	{/snippet}
</Loadable>
