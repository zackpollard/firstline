<script lang="ts">
	import { SvelteSet } from 'svelte/reactivity';
	import { resolve } from '$app/paths';
	import { api, call, type Comparison, type Monitor } from '#lib/api/index.ts';
	import { nameOf } from '#lib/config/catalog.ts';
	import ChosenBar from '#lib/config/ChosenBar.svelte';
	import { agreement, type Agreement } from '#lib/config/history.ts';
	import { resource } from '#lib/data/index.ts';
	import { plural, visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Checkbox, Empty, Loadable, Managed, PageHeader, Status, Table, Time } from '#lib/ui/index.ts';
	import UseMonitors from '../UseMonitors.svelte';

	interface Row {
		c: Comparison;
		monitor: Monitor;
		how: Agreement;
	}

	const both = resource(
		async (signal) => {
			const [comparisons, monitors] = await Promise.all([
				call(api.GET('/api/v1/monitors/comparing', { signal })),
				call(api.GET('/api/v1/monitors', { signal }))
			]);
			const byId = new Map(monitors.map((m) => [m.id, m]));
			const order: Agreement[] = ['differ', 'alone', 'unknown', 'agree', 'quiet'];
			return comparisons
				.flatMap((c): Row[] => {
					const monitor = byId.get(c.monitorId);
					return monitor ? [{ c, monitor, how: agreement(c) }] : [];
				})
				.toSorted((a, b) => order.indexOf(a.how) - order.indexOf(b.how) || a.monitor.name.localeCompare(b.monitor.name));
		},
		{ on: ['check.changed', 'settings.changed'], every: 5_000, maxAge: 60_000 }
	);

	const headings: Record<Agreement, string> = {
		differ: 'They disagree',
		alone: 'Down here, and nothing heard from there',
		unknown: "Can't tell yet",
		agree: 'They agree',
		quiet: 'Fine here, and nothing heard from there'
	};
	const admin = $derived(session.can('admin'));
	const beside = $derived(admin ? '@max-xl:pl-7.5!' : '');

	/** What somebody chose otherwise than it was. Whatever agrees is chosen until they say no. */
	const flipped = new SvelteSet<string>();
	const chosen = ({ monitor, how }: Row) => !monitor.managed && (how === 'agree' || how === 'quiet') !== flipped.has(monitor.id);
	function choose(row: Row, on: boolean) {
		if (on === chosen(row)) return;
		if (!flipped.delete(row.monitor.id)) flipped.add(row.monitor.id);
	}
	const chooseAll = (on: boolean) => both.data?.forEach((row) => choose(row, on && !row.monitor.managed));
	const selected = $derived((both.data ?? []).filter(chosen).map((row) => row.monitor));

	let using = $state.raw<Monitor[]>();
</script>

{#snippet name(row: Row)}
	{const { monitor } = $derived(row)}
	<div class="flex items-baseline gap-3">
		{#if admin}
			<Checkbox
				bare
				label="Select {monitor.name}"
				disabled={monitor.managed}
				bind:checked={() => chosen(row), (on) => choose(row, on)}
				class="relative top-[0.22em] pointer-coarse:-m-2 pointer-coarse:p-2"
			/>
		{/if}
		<div class="min-w-0">
			<a href={resolve(`signals/monitors/${monitor.id}`)} class="link font-semibold wrap-anywhere">{visible(monitor.name)}</a>
			{#if monitor.managed}
				<Managed />
				<span class="block text-sm font-normal text-ink-2">Take muted: true out of its file to use it.</span>
			{/if}
		</div>
	</div>
{/snippet}
{#snippet here({ c, monitor }: Row)}
	{#if !monitor.enabled}Off
	{:else}
		<Status group="checkState" value={c.state} label={c.noReport ? 'No report yet' : undefined} />
		{#if !c.noReport}<span class="text-sm text-ink-2"><Time at={c.since} as="lasting" /></span>{/if}
		{#if c.state !== 'ok' && monitor.lastError}
			<span class="block text-sm wrap-anywhere text-ink-2">{visible(monitor.lastError)}</span>
		{/if}
	{/if}
{/snippet}
{#snippet there({ c }: Row)}
	{#if c.other}
		<Status group="checkState" value={c.other.state} />
		<span class="text-sm text-ink-2"><Time at={c.other.since} as="lasting" /></span>
		{#if c.other.inIncident}<span class="block text-sm text-ink-2">Part of an open incident</span>
		{:else if c.other.muted}<span class="block text-sm text-ink-2">Muted</span>{/if}
	{:else}<span class="whitespace-nowrap text-ink-2">Nothing heard</span>{/if}
{/snippet}
{#snippet tool({ c }: Row)}{c.other?.source ?? nameOf('importers', c.kind)}{/snippet}

<PageHeader
	title="Compare"
	tab="Compare monitors"
	lede="What each monitor says here, beside what the tool it came from says. Once you use one, it opens incidents and counts for its component."
	back={{ href: resolve('signals/monitors'), label: 'Monitors' }}
>
	{#snippet actions()}
		{#if admin && both.data?.length}
			<Button size="small" onclick={() => chooseAll(!selected.length)}>{selected.length ? 'Choose none' : 'Choose all'}</Button>
		{/if}
	{/snippet}
</PageHeader>
<Loadable from={both} rows={8}>
	{#snippet children(rows)}
		{#if rows.length}
			{#if admin}
				<ChosenBar label="Chosen monitors" text="{plural(selected.length, 'monitor')} chosen">
					<Button
						look="primary"
						blocked={(!selected.length && 'Choose at least one') || (selected.length > 500 && 'Choose 500 at most')}
						onclick={() => void (using = selected)}
					>
						Use {selected.length === 1 ? 'it' : 'these'}
					</Button>
				</ChosenBar>
			{/if}
			<Table
				{rows}
				key={(r) => r.monitor.id}
				label="Monitors beside the tool they came from"
				group={(r) => headings[r.how]}
				columns={[
					{ label: 'Monitor', cell: name, sort: (r) => r.monitor.name, class: '@xl:w-2/5' },
					{ label: 'Here', cell: here, sort: (r) => r.c.state, class: beside },
					{ label: 'There', cell: there, sort: (r) => r.c.other?.state ?? '', class: beside },
					{ label: 'Tool', cell: tool, sort: (r) => r.c.kind, narrow: 'all', class: 'whitespace-nowrap' }
				]}
			/>
			<p class="mt-5 max-w-prose text-sm text-ink-2">
				Uptime Kuma and Healthchecks only tell Firstline when something goes down or comes back. If they tell it nothing at all,
				check that their notifications go here, under
				<a href={resolve('signals')} class="link">Sources</a>.
			</p>
		{:else}
			<Empty title="Nothing to compare">
				Monitors that you move from another tool are here until you use them.
				{#snippet actions()}
					{#if admin}<Button href={resolve('signals/monitors/import')}>Move from another tool</Button>{/if}
				{/snippet}
			</Empty>
		{/if}
	{/snippet}
</Loadable>
{#if using}
	<UseMonitors
		bind:open={() => true, (open) => !open && (using = undefined)}
		monitors={using}
		ondone={async () => {
			flipped.clear();
			await both.refresh();
		}}
	/>
{/if}
