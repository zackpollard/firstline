<script lang="ts">
	import Pencil from '@lucide/svelte/icons/pencil';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { api, call, type Memory } from '#lib/api/index.ts';
	import { resource, shared, refreshMemories, names } from '#lib/data/index.ts';
	import { author, kindHelp, kinds, lastUse, linksOf, relationName } from '#lib/config/memory.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { visible } from '#lib/format.ts';
	import { Button, confirm, Facts, Loadable, Menu, Notice, PageHeader, Section, Time, toast } from '#lib/ui/index.ts';
	import Target from '#lib/parts/MemoryTarget.svelte';
	import Review from '../Review.svelte';
	import Editor from '../Editor.svelte';
	import Disagreement from './Disagreement.svelte';
	const id = $derived(page.params['id']!);
	const detail = resource((signal) => call(api.GET('/api/v1/memories/{id}', { params: { path: { id } }, signal })), {
		on: ['memory.changed', 'settings.changed']
	});
	let editing = $state('');
	async function remove(m: Memory) {
		const gone = await confirm({
			title: `Delete “${visible(m.title)}”?`,
			body: "This removes the memory and all its links. It can't be undone.",
			action: 'Delete memory',
			danger: true,
			run: async () => {
				try {
					await call(api.DELETE('/api/v1/memories/{id}', { params: { path: { id: m.id }, query: { version: m.version } } }));
				} catch (e) {
					await detail.refresh();
					throw e;
				}
			}
		});
		if (gone) {
			toast.ok('Memory deleted.');
			await refreshMemories();
			await goto(resolve('memory'));
		}
	}
	const back = { href: resolve('memory'), label: 'Memory' };
</script>

<Loadable from={detail}>
	{#snippet children(data)}
		{const m = $derived(data.memory)}
		{const links = $derived(linksOf(m.id, data.links))}
		<div class="wrap-anywhere">
			{#if editing === m.id}
				<PageHeader title="Edit memory" {back} />
				{#key m.id}<Editor
						{data}
						refresh={() => detail.refresh()}
						oncancel={() => (editing = '')}
						ondone={async () => {
							await detail.refresh();
							editing = '';
						}}
					/>{/key}
			{:else}
				{#snippet actions()}
					{#if m.status !== 'retired'}
						<Review memory={m} size="normal" refresh={() => detail.refresh()} />
						<Button icon={Pencil} needs="responder" onclick={() => void (editing = m.id)}>Edit</Button>
					{/if}
					<Menu
						label="More for {visible(m.title)}"
						items={[{ label: 'Delete', icon: Trash2, danger: true, needs: 'responder', run: () => void remove(m) }]}
					/>
				{/snippet}
				<PageHeader title={visible(m.title)} {back} {actions} />
				{#each m.status === 'retired' ? [] : links.filter((l) => l.relation === 'contradicts') as l (l.other + l.incoming)}
					{const other = $derived(shared.memories.data?.find((o) => o.id === l.other))}
					{#if other}
						<Disagreement memory={m} {other} incoming={l.incoming} refresh={() => detail.refresh()} />
					{:else if !l.other.startsWith('mem_') || shared.memories.error}
						<Notice
							tone="warn"
							class="mb-5"
							title={l.other.startsWith('rbk_')
								? 'This memory disagrees with a runbook'
								: l.other.startsWith('inc_')
									? 'This memory disagrees with an incident'
									: 'These memories disagree'}
						>
							{relationName(l.relation, l.incoming)}
							<Target id={l.other} />
						</Notice>
					{/if}
				{/each}
				<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_21rem]">
					<div class="min-w-0 space-y-10">
						<p class="border-t-2 border-ink pt-5 text-[1.0625rem] whitespace-pre-wrap">{visible(m.body)}</p>
						{#if links.length}<Section title="Links">
								<ul class="space-y-2">
									{#each links as l}<li>{relationName(l.relation, l.incoming)} <Target id={l.other} /></li>{/each}
								</ul>
							</Section>{/if}
					</div>
					<div class="space-y-10">
						{#snippet kind()}{kinds[m.kind]}
							<p class="text-sm text-ink-2">{kindHelp[m.kind]}</p>{/snippet}
						{#snippet about()}
							{#each m.components as slug}
								{const component = $derived(shared.components.data?.find((c) => c.slug === slug))}
								<p>
									{#if component}<a class="link" href={resolve(`components/${component.id}`)}>
											{component.name}
										</a>{:else}{slug}{/if}
								</p>
							{:else}No specific component{/each}
						{/snippet}
						<Section title="What this is">
							<Facts
								facts={[
									{ label: 'Kind', value: kind },
									{ label: 'About', value: about }
								]}
							/>
						</Section>
						<Section title="Details">
							<div class="space-y-2">
								{#if m.status === 'retired'}<p class="font-semibold">Retired</p>{/if}
								<p>
									Written by {author(m)}{#if m.incidentId}
										{m.author.kind === 'agent' ? ' during ' : ' · From '}<Target id={m.incidentId} short />{/if}
									<Time at={m.writtenAt} />
								</p>
								<p>
									{#if m.confirmedAt}Confirmed by {names.user(m.confirmedBy?.id ?? '')} <Time at={m.confirmedAt} />{:else}Not
										confirmed yet{/if}
								</p>
								<p>{lastUse(m.lastUsedAt, slowClock.now)}</p>
							</div>
						</Section>
					</div>
				</div>
			{/if}
		</div>
	{/snippet}
</Loadable>
