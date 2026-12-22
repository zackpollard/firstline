<!-- What would come in, what would be different, and what can't. Nothing is added until somebody presses the button. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { SvelteSet } from 'svelte/reactivity';
	import { api, call, type ImportedMonitor, type Proposal } from '#lib/api/index.ts';
	import type { Provider } from '#lib/config/catalog.ts';
	import ChosenBar from '#lib/config/ChosenBar.svelte';
	import { kinds, target } from '#lib/config/monitors.ts';
	import { names } from '#lib/data/index.ts';
	import { plural, visible } from '#lib/format.ts';
	import { Button, Checkbox, Empty, Section, Table } from '#lib/ui/index.ts';

	interface Props {
		provider: Provider;
		list: readonly Proposal[];
		onadded: (added: ImportedMonitor[]) => void;
		onback: () => void;
	}
	let { provider, list, onadded, onback }: Props = $props();

	type Row = Proposal & { id: number };
	const headings = [
		'These come in with a difference',
		'These are paused there, and stay out unless you choose them',
		"These can't come in",
		'These come in as they are'
	];
	const paused = ({ monitor }: Proposal) => monitor?.enabled === false;
	const rank = (row: Row) => (!row.monitor ? 2 : paused(row) ? 1 : row.changed.length ? 0 : 3);
	const rows = $derived(list.map((proposal, id): Row => ({ ...proposal, id })).toSorted((a, b) => rank(a) - rank(b)));

	const left = new SvelteSet(untrack(() => list.flatMap((proposal, id) => (paused(proposal) ? [id] : []))));
	const chosen = $derived(rows.filter((row) => row.monitor && !left.has(row.id)));
	const possible = $derived(rows.filter((row) => row.monitor));

	const kindName = (kind: string) => kinds.find((k) => k.value === kind)!.label;
	const beside = '@max-xl:pl-7.5!';

	async function add() {
		const monitors = chosen.flatMap((row) => (row.monitor ? [row.monitor] : []));
		onadded(await call(api.POST('/api/v1/monitors/import', { body: { kind: provider.kind, monitors } })));
	}
</script>

{#snippet name(row: Row)}
	<div class="flex items-baseline gap-3">
		{#if row.monitor}
			<Checkbox
				bare
				label="Bring in {row.theirName}"
				bind:checked={() => !left.has(row.id), (on) => void (on ? left.delete(row.id) : left.add(row.id))}
				class="relative top-[0.22em] pointer-coarse:-m-2 pointer-coarse:p-2"
			/>
		{:else}<span class="w-[1.15rem] shrink-0" aria-hidden="true"></span>{/if}
		<div class="min-w-0">
			<span class="font-semibold wrap-anywhere">{visible(row.monitor?.name ?? row.theirName)}</span>
			{#if row.monitor}
				<span class={['block text-sm font-normal wrap-anywhere text-ink-2', row.monitor.kind !== 'heartbeat' && 'font-mono']}>
					{visible(target({ intervalSeconds: 0, ...row.monitor }))}
				</span>
			{/if}
		</div>
	</div>
{/snippet}
{#snippet different(row: Row)}
	{#if row.refused}<span class="text-ink-2">{visible(row.refused)}</span>{/if}
	{#each row.changed as change (change)}<span class="block">{visible(change)}</span>{/each}
	{#if row.muted}<span class="block text-ink-2">Its check is muted, so this one will be too.</span>{/if}
{/snippet}
{#snippet kind(row: Row)}{row.monitor ? kindName(row.monitor.kind) : ''}{/snippet}
{#snippet component(row: Row)}
	{#if row.monitor}
		{#if row.check.componentId}
			<span class="hidden text-ink-2 @max-xl:inline">Belongs to</span> {names.component(row.check.componentId)}
		{:else}<span class="whitespace-nowrap">No component</span>{/if}
	{/if}
{/snippet}

{#if rows.length}
	<ChosenBar label="Chosen monitors" text="{chosen.length} of {possible.length} chosen">
		<Button
			look="primary"
			blocked={(!chosen.length && 'Choose at least one') ||
				(chosen.length > 500 && 'Choose 500 at most, and the rest after that')}
			onclick={add}
		>
			Add {plural(chosen.length, 'monitor')}
		</Button>
	</ChosenBar>
	<Section
		title="What {provider.name} has"
		count={rows.length}
		help="Once they're in, they open no incidents until you've compared them."
	>
		{#snippet actions()}
			<Button size="small" onclick={() => (chosen.length ? possible.forEach((row) => left.add(row.id)) : left.clear())}>
				{chosen.length ? 'Choose none' : 'Choose all'}
			</Button>
			<Button size="small" onclick={onback}>Read it again</Button>
		{/snippet}
		<Table
			{rows}
			key={(r) => String(r.id)}
			label="What {provider.name} has"
			group={(row) => headings[rank(row)]!}
			columns={[
				{ label: 'Monitor', cell: name, sort: (r) => r.theirName, class: '@xl:w-2/5' },
				{ label: "What's different", cell: different, narrow: 'label', class: beside },
				{ label: 'Kind', cell: kind, sort: (r) => r.monitor?.kind ?? '', narrow: 'all' },
				{ label: 'Belongs to', cell: component, narrow: 'label', class: beside }
			]}
		/>
	</Section>
{:else}
	<Empty title="There's nothing in it">
		{provider.name} has no monitors there.
		{#snippet actions()}<Button onclick={onback}>Back</Button>{/snippet}
	</Empty>
{/if}
