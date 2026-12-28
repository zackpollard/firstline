<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { untrack } from 'svelte';
	import { api, call, type Incident } from '#lib/api/index.ts';
	import { names, resource, shared } from '#lib/data/index.ts';
	import { duration, listed } from '#lib/format.ts';
	import MergedInto from '#lib/room/MergedInto.svelte';
	import { needs } from '#lib/needs/needs.svelte.ts';
	import { lasted, mostPressing } from '#lib/room/incident.ts';
	import OpenIncident from '#lib/room/OpenIncident.svelte';
	import { Button, Empty, Loadable, PageHeader, SearchInput, Section, Select, Status, Table, Time } from '#lib/ui/index.ts';
	import { withPage, type Pages } from './pages.ts';

	const PAGE = 50;

	// The filters are in the address, so going back from an incident finds the list as it was.
	const search = $derived(page.url.searchParams.get('search') ?? '');
	const componentId = $derived(page.url.searchParams.get('component') ?? '');
	const filtered = $derived(search !== '' || componentId !== '');

	function filter(name: 'search' | 'component', value: string) {
		const query = new URLSearchParams([...page.url.searchParams]);
		if (value) query.set(name, value);
		else query.delete(name);
		const { size } = query;
		void goto(`${resolve('incidents')}${size ? `?${query}` : ''}`, { replace: true, reset: false });
	}

	const list = (query: { status: 'open' | 'resolved'; before?: number; limit: number }, signal?: AbortSignal) =>
		call(
			api.GET('/api/v1/incidents', {
				params: { query: { ...query, ...(search && { search }), ...(componentId && { componentId }) } },
				...(signal && { signal })
			})
		);

	const open = resource((signal) => list({ status: 'open', limit: 200 }, signal), {
		on: ['incident.*'],
		keep: true,
		every: 1_000
	});
	const key = $derived(`${search}\n${componentId}`);
	const resolved = resource(
		async (signal) => {
			const asked = key;
			return { asked, page: await list({ status: 'resolved', limit: PAGE }, signal) };
		},
		{ on: ['incident.merged', 'incident.resolved', 'incident.reopened'], keep: true }
	);

	let pages = $state.raw<Pages>({ key: '', rows: [], all: false });
	$effect.pre(() => {
		const first = resolved.data;
		if (first)
			pages = withPage(
				untrack(() => pages),
				first.asked,
				first.page,
				PAGE
			);
	});
	// One that was reopened is in the list above.
	const past = $derived(pages.rows.filter((i) => !open.data?.some((o) => o.id === i.id)));

	async function showOlder() {
		const asked = pages.key;
		const page = await list({ status: 'resolved', before: pages.rows.at(-1)!.number, limit: PAGE });
		if (asked === pages.key) pages = withPage(pages, asked, page, PAGE);
	}

	const waitingFor = $derived(new Set(needs.groups.map((group) => group.incidentId)));
	const affected = (incident: Incident) => listed(incident.components.map((c) => names.component(c.componentId)));
</script>

{#snippet title(incident: Incident)}
	<a href={resolve(`incidents/${incident.number}`)} class="link font-semibold">
		<span class="figures mr-1 font-normal text-ink-2">#{incident.number}</span>
		{incident.title}
	</a>
	{#if incident.mergedInto}<p class="text-sm text-ink-2"><MergedInto into={incident.mergedInto} /></p>{/if}
{/snippet}
{#snippet severity(incident: Incident)}<Status group="severity" value={incident.severity} />{/snippet}
{#snippet components(incident: Incident)}{affected(incident) || 'Nothing'}{/snippet}
{#snippet opened(incident: Incident)}<Time at={incident.openedAt} as="full" />{/snippet}
{#snippet length(incident: Incident)}{duration(lasted(incident))}{/snippet}

<PageHeader title="Incidents" lede="What went wrong, what was done about it, and how long it took.">
	{#snippet actions()}
		<Button icon={Plus} needs="responder" href={resolve('incidents/new')}>Open an incident</Button>
	{/snippet}
</PageHeader>

<search class="mb-8 flex flex-wrap gap-2.5">
	<SearchInput
		bind:value={() => search, (next) => filter('search', next)}
		label="Search incidents"
		class="min-w-56 flex-1 sm:max-w-80"
	/>
	<Select
		label="Component"
		value={componentId}
		onchange={(event) => filter('component', event.currentTarget.value)}
		options={[
			{ value: '', label: 'Every component' },
			...(shared.components.data ?? []).map((c) => ({ value: c.id, label: c.name }))
		]}
		class="min-w-48 flex-1 sm:max-w-60"
	/>
	{#if filtered}<Button look="quiet" href={resolve('incidents')}>Show all</Button>{/if}
</search>

<div class="space-y-10">
	<Section title="Open" count={open.data?.length || undefined}>
		<Loadable from={open} rows={2}>
			{#snippet children(incidents)}
				{#if incidents.length}
					<ul class="border-t border-line-strong">
						{#each mostPressing(incidents, waitingFor) as incident (incident.id)}<OpenIncident {incident} />{/each}
					</ul>
				{:else if filtered}
					<p class="text-ink-2">No open incident matches.</p>
				{:else}
					<Empty title="No open incidents" tone="ok">They open by themselves when a check fails for long enough.</Empty>
				{/if}
			{/snippet}
		</Loadable>
	</Section>

	<Section title="Resolved or merged">
		<Loadable from={resolved}>
			{#snippet children()}
				{#if past.length}
					<Table
						rows={past}
						key={(i) => i.id}
						label="Resolved or merged incidents"
						columns={[
							{ label: 'Incident', cell: title, sort: (i) => i.number },
							{
								label: 'Severity',
								cell: severity,
								sort: (i) => ({ minor: 1, major: 2, critical: 3 })[i.severity],
								narrow: 'label'
							},
							{ label: 'Affected', cell: components, narrow: 'all' },
							{ label: 'Opened', cell: opened, sort: (i) => i.openedAt },
							{ label: 'Lasted', cell: length, sort: lasted, align: 'end' }
						]}
					/>
					{#if !pages.all}<div class="mt-4">
							<Button disabled={pages.key !== key} onclick={showOlder}>Show older ones</Button>
						</div>{/if}
				{:else if filtered}
					<Empty title="Nothing matches">
						Search looks at titles, numbers and summaries.
						{#snippet actions()}<Button href={resolve('incidents')}>Show all incidents</Button>{/snippet}
					</Empty>
				{:else}
					<Empty title="Nothing has gone wrong yet">Incidents stay here after they're over, with everything that was done.</Empty>
				{/if}
			{/snippet}
		</Loadable>
	</Section>
</div>
