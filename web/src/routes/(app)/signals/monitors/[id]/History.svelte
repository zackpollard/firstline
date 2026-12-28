<!-- What's known about one monitor's past. Make a new one for another monitor. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { api, call, type Incident, type Monitor } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import Chips from '#lib/config/Chips.svelte';
	import { spans, stepsOf, type Span } from '#lib/config/history.ts';
	import { percentText } from '#lib/config/uptime.ts';
	import { resource } from '#lib/data/index.ts';
	import { duration, shortDate } from '#lib/format.ts';
	import MergedInto from '#lib/room/MergedInto.svelte';
	import { Empty, Loadable, Section, Table, Time } from '#lib/ui/index.ts';
	import ResponseChart from './ResponseChart.svelte';
	import Runs from './Runs.svelte';

	let { monitor }: { monitor: Monitor } = $props();
	const { id, checkId, kind } = $derived(monitor);
	const heartbeat = $derived(kind === 'heartbeat');

	let span = $state<Span>('1');
	const spoken = $derived(spans.find((s) => s.value === span)!.spoken);
	const lastRunAt = $derived(monitor.lastRunAt);
	const history = resource(
		async (signal) => {
			void lastRunAt; // A new result is in here too.
			const days = Number(span);
			const found = await call(api.GET('/api/v1/monitors/{id}/history', { params: { path: { id }, query: { days } }, signal }));
			// While another span loads, the old hours are still about the old one.
			return { ...found, span };
		},
		{
			on: ['check.changed', 'incident.*'],
			when: (e) => e.type !== 'check.changed' || e.objectId === checkId,
			every: 2_000,
			maxAge: 15_000,
			keep: true
		}
	);
	const figures = [
		{ of: 'day', label: 'Last 24 hours' },
		{ of: 'month', label: 'Last 30 days' },
		{ of: 'year', label: 'Last year' }
	] as const;
</script>

{#snippet incidentTitle(incident: Incident)}
	<a href={resolve(`incidents/${incident.number}`)} class="link font-semibold">#{incident.number} {incident.title}</a>
	{#if incident.mergedInto}<p class="text-sm text-ink-2"><MergedInto into={incident.mergedInto} /></p>{/if}
{/snippet}
{#snippet incidentWhen(incident: Incident)}<Time at={incident.openedAt} />{/snippet}
{#snippet incidentLength(incident: Incident)}
	{incident.resolvedAt ? duration(Date.parse(incident.resolvedAt) - Date.parse(incident.openedAt)) : 'Still open'}
{/snippet}

<Loadable from={history} rows={8}>
	{#snippet children({ uptime, hours, runs, incidents, span: loaded })}
		<div class="space-y-10">
			{#if heartbeat}
				<Section title="Runs" help={runs.length ? 'What the job said, newest first.' : undefined}>
					{#if runs.length}<Runs {monitor} {runs} />
					{:else}<Empty title="No reports yet">Each time the job reports in, it's listed here with what it said.</Empty>{/if}
				</Section>
			{/if}
			<Section title="Uptime">
				<dl class="grid grid-cols-3 gap-x-4">
					{#each figures as { of, label } (of)}
						<div>
							<dt class="text-sm text-ink-2">{label}</dt>
							<dd class={['sign figures', uptime[of] === null ? 'mt-1 text-lg text-ink-3' : 'text-2xl sm:text-3xl']}>
								{percentText(uptime[of])}
							</dd>
						</div>
					{/each}
				</dl>
				{#if uptime.since}
					<p class="mt-2 text-sm text-ink-3">
						Known since {shortDate(uptime.since)}. Times when it wasn't checked don't count.
					</p>
				{/if}
			</Section>
			{#if !heartbeat}
				<Section title="Response time">
					<div class="mb-5">
						<Chips bind:value={span} label="How far back" options={spans} />
					</div>
					{#if hours.length}
						{#key loaded}
							<ResponseChart steps={stepsOf(hours, loaded, slowClock.now)} {spoken} />
						{/key}
					{:else}<Empty title="Nothing in {spoken}">It hasn't been checked in that time.</Empty>{/if}
				</Section>
			{/if}
			<Section title="Incidents" count={incidents.length || undefined}>
				{#if incidents.length}
					<Table
						rows={incidents}
						key={(i) => i.id}
						label="Incidents with {monitor.name}"
						columns={[
							{ label: 'Incident', cell: incidentTitle },
							{ label: 'Opened', cell: incidentWhen },
							{ label: 'Lasted', cell: incidentLength }
						]}
					/>
				{:else}
					<Empty title="No incidents so far" tone="ok" />
				{/if}
			</Section>
		</div>
	{/snippet}
</Loadable>
