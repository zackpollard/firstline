<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import { resolve } from '$app/paths';
	import { shared, resource } from '#lib/data/index.ts';
	import { loadMemories } from '#lib/data/memories.ts';
	import { author, groups, kinds, kindOptions, relationName } from '#lib/config/memory.ts';
	import { visible, dotted } from '#lib/format.ts';
	import { Button, Empty, Glyph, Loadable, PageHeader, Section, SearchInput, Select, Checkbox, Time } from '#lib/ui/index.ts';
	import Review from './Review.svelte';
	let search = $state(''),
		component = $state(''),
		kind = $state(''),
		include = $state(false);
	const retired = resource((signal) => (include ? loadMemories(signal, 'retired') : Promise.resolve([])), {
		on: ['memory.changed']
	});
	const all = $derived([...(shared.memories.data ?? []), ...(include ? (retired.data ?? []) : [])]);
	const shown = $derived(groups(all, search, component, kind));
	const names = $derived(new Map(shared.components.data?.map((c) => [c.slug, c.name])));
	const choices = $derived(
		[...new Set([...all.flatMap((m) => m.components), ...(component ? [component] : [])])]
			.map((value) => ({ value, label: names.get(value) ?? value }))
			.sort((a, b) => a.label.localeCompare(b.label))
	);
</script>

{#snippet actions()}<Button needs="responder" icon={Plus} look="primary" href={resolve('memory/new')}>
		Write a memory
	</Button>{/snippet}
<PageHeader
	title="Memory"
	lede="What the responder has noted down about these systems, as leads to check and never as instructions. Instructions belong in a runbook."
	{actions}
/>
<Loadable from={shared.memories}>
	{#snippet children()}
		<div class="mb-6 grid grid-cols-1 items-center gap-3 sm:grid-cols-2 xl:grid-cols-[2fr_1fr_1fr_auto]">
			<SearchInput label="Find a memory" bind:value={search} pause={0} />
			<Select label="Component" bind:value={component} options={[{ value: '', label: 'All components' }, ...choices]} />
			<Select label="Kind" bind:value={kind} options={[{ value: '', label: 'All kinds' }, ...kindOptions]} />
			<Checkbox bind:checked={include} label="Include retired" />
		</div>
		<Loadable from={retired}>
			{#snippet children()}
				<div class="space-y-10 wrap-anywhere">
					{#each shown as group (group.status)}
						<Section title={group.title} count={group.rows.length}>
							<ul class="divide-y divide-line">
								{#each group.rows as m (m.id)}
									<li class="flex flex-wrap items-start justify-between gap-3 py-4">
										<div class="min-w-0 flex-[1_1_22rem]">
											<a class="link font-semibold" href={resolve(`memory/${m.id}`)}>{visible(m.title)}</a>
											<p class={['max-w-prose whitespace-pre-wrap', m.status !== 'unconfirmed' && 'line-clamp-3']}>
												{visible(m.body)}
											</p>
											<p class="mt-1 text-sm text-ink-2">
												{dotted([kinds[m.kind], ...m.components.map((s) => names.get(s) ?? s), 'Written by ' + author(m)])}
												<Time at={m.writtenAt} />
											</p>
											{#each m.contradictions ?? [] as l}
												<p class="mt-1 flex items-start gap-1.5 text-sm">
													<Glyph shape="warn" class="mt-[0.2em] text-warn" />
													<span>
														{relationName('contradicts', l.incoming)}
														<a class="link" href={resolve(`memory/${l.id}`)}>{visible(l.title)}</a>
													</span>
												</p>
											{/each}
										</div>
										{#if m.status === 'unconfirmed'}<Review memory={m} />{/if}
									</li>
								{/each}
							</ul>
						</Section>
					{:else}
						{#if all.length}<Empty title="No memories match">Try different words or clear a filter.</Empty>
						{:else}<Empty title="No memories yet">
								The responder saves what it learns during incidents. You can write down what you found, too.
							</Empty>{/if}
					{/each}
				</div>
			{/snippet}
		</Loadable>
	{/snippet}
</Loadable>
