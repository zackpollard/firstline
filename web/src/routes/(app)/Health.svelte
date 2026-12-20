<!-- How every component is, by group. What works is a name; what doesn't gets a word and a time. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { Component, ComponentGroup } from '#lib/api/index.ts';
	import { Status, Time } from '#lib/ui/index.ts';

	let { components, groups }: { components: readonly Component[]; groups: readonly ComponentGroup[] } = $props();

	const shown = $derived(
		[
			...groups.toSorted((a, b) => a.position - b.position).map((g) => ({ id: g.id as string | null, name: g.name })),
			{ id: null, name: groups.length ? 'Not in a group' : 'Everything' }
		].flatMap((group) => {
			const known = new Set(groups.map((g) => g.id));
			const inside = components
				.filter((c) => (group.id === null ? !c.groupId || !known.has(c.groupId) : c.groupId === group.id))
				.toSorted((a, b) => Number(a.status === 'operational') - Number(b.status === 'operational') || a.position - b.position);
			return inside.length ? [{ ...group, inside, fine: inside.filter((c) => c.status === 'operational').length }] : [];
		})
	);
</script>

<div class="grid grid-cols-1 gap-x-10 gap-y-7 sm:grid-cols-2 xl:grid-cols-4">
	{#each shown as group (group.id)}
		<section class="min-w-0">
			<h3 class="flex items-baseline justify-between gap-3 border-b border-line-strong pb-1 text-lg">
				{group.name}
				<span class="figures text-sm font-normal text-ink-2">
					{group.fine === group.inside.length ? 'all fine' : `${group.fine} of ${group.inside.length} fine`}
				</span>
			</h3>
			<ul class="mt-1">
				{#each group.inside as component (component.id)}
					<li>
						<a
							href={resolve(`components/${component.id}`)}
							class="-mx-1.5 flex min-h-8 items-center gap-2.5 rounded-sm px-1.5 hover:bg-hover pointer-coarse:min-h-11"
						>
							<Status group="componentStatus" value={component.status} look="glyph" />
							<span class={['min-w-0 flex-1 truncate', component.status !== 'operational' && 'font-semibold']}>
								{component.name}
							</span>
							{#if component.status !== 'operational'}<Time at={component.statusSince} class="text-sm text-ink-2" />{/if}
						</a>
					</li>
				{/each}
			</ul>
		</section>
	{/each}
</div>
