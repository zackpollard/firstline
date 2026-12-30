<script lang="ts">
	import FromPlugin from '#lib/parts/FromPlugin.svelte';
	import FileCode from '@lucide/svelte/icons/file-code';
	import FolderInput from '@lucide/svelte/icons/folder-input';
	import KeyRound from '@lucide/svelte/icons/key-round';
	import Plus from '@lucide/svelte/icons/plus';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, call } from '#lib/api/index.ts';
	import { whyIgnored, writeFilter } from '#lib/config/checks.ts';
	import Chips from '#lib/config/Chips.svelte';
	import { milliseconds } from '#lib/config/history.ts';
	import { loadChecks } from '#lib/config/load.ts';
	import {
		byComponent,
		filterMonitors,
		kinds,
		moreKey,
		problemCount,
		problemKeyPrefix,
		readMonitorFilter,
		stateOf,
		target,
		type Kind,
		type MonitorFilter,
		type MonitorRow,
		type MonitorState
	} from '#lib/config/monitors.ts';
	import { names, resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import { toneText } from '#lib/ui/tones.ts';
	import {
		Button,
		Empty,
		Loadable,
		Managed,
		Menu,
		PageTitle,
		SearchInput,
		Section,
		Select,
		Sheet,
		Status,
		Table,
		Time
	} from '#lib/ui/index.ts';
	import { words } from '#lib/words.ts';
	import { MonitorActions } from './actions.svelte.ts';
	import ComparingNotice from './ComparingNotice.svelte';
	import MonitorForm from './MonitorForm.svelte';
	import MonitorSheets from './MonitorSheets.svelte';
	import PingKey from './PingKey.svelte';

	const PAGE = 200;

	const monitors = resource((signal) => call(api.GET('/api/v1/monitors', { signal })), {
		on: ['check.changed', 'settings.changed'],
		every: 2_000,
		maxAge: 30_000
	});
	const checks = loadChecks();
	const act = new MonitorActions(() => Promise.all([monitors.refresh(), checks.refresh()]));

	let adding = $state(false);
	let pingKey = $state(false);
	let limit = $state(PAGE);

	const filter = $derived(readMonitorFilter(page.url.searchParams));
	const set = (changes: Partial<MonitorFilter>) => {
		limit = PAGE;
		return goto(`${resolve('signals/monitors')}${writeFilter({ ...filter, ...changes })}`, { replace: true, reset: false });
	};

	const rows = $derived.by(() => {
		const all = checks.data ?? [];
		const byId = new Map(all.map((c) => [c.id, c]));
		return (monitors.data ?? []).map((monitor): MonitorRow => {
			const check = byId.get(monitor.checkId);
			// The problems of an app report that fire and aren't muted are its trouble too. The check that says how
			// much was left out isn't one of them, but on its own it still files the monitor under firing.
			const prefix = problemKeyPrefix(monitor.id);
			const own =
				monitor.kind === 'app' ? all.filter((c) => c.sourceId === 'src_builtin' && c.externalKey?.startsWith(prefix)) : [];
			const left = own.find((c) => c.externalKey === prefix + moreKey && c.state === 'firing' && !c.muted);
			return {
				monitor,
				check,
				component: check?.componentId ? names.component(check.componentId) : '',
				problems: own.filter((c) => c.externalKey !== prefix + moreKey && c.state === 'firing' && !c.muted).length,
				more: left ? visible(left.summary) || 'More than it shows' : ''
			};
		});
	});
	const withoutState = $derived(filterMonitors(rows, { ...filter, state: '' }));
	const shown = $derived(byComponent(filterMonitors(withoutState, { search: '', kind: '', state: filter.state })));
	const comparing = $derived(rows.some((r) => r.monitor.comparing));
	const states = $derived(
		(['', 'firing', 'unknown', 'ok', 'off', ...(comparing ? ['comparing' as const] : [])] as MonitorState[]).map((value) => ({
			value,
			label: value === '' ? 'All' : value === 'off' ? 'Off' : value === 'comparing' ? 'Comparing' : words.checkState[value].label,
			count: filterMonitors(withoutState, { search: '', kind: '', state: value }).length,
			...(value && value !== 'off' && value !== 'comparing' && { mark: words.checkState[value] })
		}))
	);
	const kindName = (kind: Kind) => kinds.find((k) => k.value === kind)!.label;
</script>

<PageTitle title="Monitors · Signals" />

{#snippet name({ monitor }: MonitorRow)}
	<a href={resolve(`signals/monitors/${monitor.id}`)} class="link font-semibold">{visible(monitor.name)}</a>
	<FromPlugin from={monitor} monitor />
	{#if monitor.managed}<Managed />{/if}
	<span class="block text-sm font-normal wrap-anywhere text-ink-2">
		{#if monitor.kind === 'heartbeat'}{target(monitor)}{:else}<span class="font-mono">
				{visible(target(monitor))}
			</span>{#if monitor.runnerId}, from {names.runner(monitor.runnerId)}{/if}{/if}
	</span>
{/snippet}
{#snippet kind({ monitor }: MonitorRow)}{kindName(monitor.kind)}{/snippet}
{#snippet result({ monitor }: MonitorRow)}
	{#if monitor.lastRunAt}<Time at={monitor.lastRunAt} />{#if monitor.lastLatencyMs !== null && monitor.enabled}, <span
				class="figures whitespace-nowrap"
			>
				{milliseconds(monitor.lastLatencyMs)}
			</span>{/if}
	{:else if monitor.kind === 'heartbeat'}
		<button type="button" class="link whitespace-nowrap" onclick={() => (act.setup = { id: monitor.id })}>
			How it reports in
		</button>
	{:else}Not yet{/if}
{/snippet}
{#snippet state(row: MonitorRow)}
	{const { monitor, check } = $derived(row)}
	{#if !monitor.enabled}Off
	{:else if check}
		<Status
			group="checkState"
			value={check.state}
			label={check.state === 'unknown' && !monitor.lastRunAt
				? 'Waiting'
				: monitor.kind === 'app' && check.state === 'ok'
					? 'Answers'
					: undefined}
		/>
		<!-- Phones have no room for this as a column. -->
		<span class="hidden text-sm text-ink-2 @max-xl:inline">{@render result(row)}</span>
		{#if monitor.kind === 'app' && (row.problems > 0 || row.more)}
			<span class="block text-sm {toneText[words.checkState.firing.tone]}">{problemCount(row.problems, row.more)}</span>
		{/if}
		{#if monitor.lastError}<span class="block text-sm wrap-anywhere text-ink-2">{visible(monitor.lastError)}</span>{/if}
		{#if monitor.comparing}<span class="block text-sm text-ink-2">Comparing</span>
		{:else if check.muted || (check.state === 'firing' && whyIgnored(check))}
			<span class="block text-sm text-ink-2">{whyIgnored(check)}</span>
		{/if}
	{/if}
{/snippet}
{#snippet more({ monitor }: MonitorRow)}<Menu label="More for {monitor.name}" items={act.menu(monitor)} />{/snippet}
{#snippet add()}
	{#if session.can('admin')}<Button look="primary" icon={Plus} onclick={() => void (adding = true)}>Add a monitor</Button>{/if}
{/snippet}

<Section
	title="Monitors"
	count={monitors.data?.length || undefined}
	help="What Firstline watches by itself: websites, ports, DNS, machines, jobs that report in, and what apps say about themselves."
>
	{#snippet actions()}
		{#if monitors.data?.length}
			{@render add()}
			<Menu
				label="More for monitors"
				items={[
					{
						label: 'Move from another tool',
						icon: FolderInput,
						needs: 'admin',
						href: resolve('signals/monitors/import')
					},
					{ label: 'Ping key', icon: KeyRound, needs: 'admin', run: () => (pingKey = true) },
					{
						label: 'Show all as a config file',
						icon: FileCode,
						run: () => (act.text = { title: 'All monitors as a config file' })
					}
				]}
			/>
		{/if}
	{/snippet}
	<Loadable from={monitors} rows={10}>
		{#snippet children(list)}
			{#if list.length}
				<div class="mb-6 space-y-3">
					{#if comparing}<ComparingNotice />{/if}
					<Chips value={filter.state} label="Filter by state" options={states} onchange={(state) => set({ state })} />
					<div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
						<SearchInput
							class="sm:col-span-2"
							bind:value={() => filter.search, (search) => void set({ search })}
							label="Find a monitor"
						/>
						<Select
							label="Kind"
							bind:value={() => filter.kind, (kind) => void set({ kind })}
							options={[{ value: '' as const, label: 'Every kind' }, ...kinds]}
						/>
					</div>
				</div>
				{#if shown.length}
					<Table
						rows={shown.slice(0, limit)}
						key={(r) => r.monitor.id}
						label="Monitors"
						group={(r) => r.component || 'Without a component'}
						dimmed={(r) => !r.monitor.enabled}
						actions={more}
						columns={[
							{ label: 'Monitor', cell: name, sort: (r) => r.monitor.name, class: '@xl:w-2/5' },
							{ label: 'State', cell: state, sort: (r) => stateOf(r), narrow: 'label' },
							{ label: 'Kind', cell: kind, sort: (r) => kindName(r.monitor.kind), narrow: 'all', class: 'whitespace-nowrap' },
							{
								label: 'Last result',
								cell: result,
								sort: (r) => r.monitor.lastRunAt ?? '',
								narrow: 'all',
								class: 'whitespace-nowrap'
							}
						]}
					/>
					{#if shown.length > limit}
						<Button class="mt-6" onclick={() => void (limit += PAGE)}>Show {Math.min(PAGE, shown.length - limit)} more</Button>
					{/if}
				{:else}
					<Empty title="Nothing matches these filters">
						{#snippet actions()}<Button onclick={() => set({ search: '', state: '', kind: '' })}>
								Clear the filters
							</Button>{/snippet}
					</Empty>
				{/if}
			{:else}
				<Empty title="No monitors yet">
					Add a website, a port or a job. If Uptime Kuma or Healthchecks watches them now, bring in everything at once, and
					compare before you switch over.
					{#snippet actions()}
						{@render add()}
						{#if session.can('admin')}
							<Button href={resolve('signals/monitors/import')}>Move from another tool</Button>
							<Button look="quiet" onclick={() => void (pingKey = true)}>Ping key</Button>
						{/if}
					{/snippet}
				</Empty>
			{/if}
		{/snippet}
	</Loadable>
</Section>

<Sheet bind:open={adding} title="Add a monitor">
	<MonitorForm
		ondone={async (made) => {
			await act.reload();
			adding = false;
			if (made?.url) act.setup = { id: made.monitor.id, url: made.url };
		}}
		oncancel={() => (adding = false)}
	/>
</Sheet>
<Sheet bind:open={pingKey} title="Ping key"><PingKey /></Sheet>
<MonitorSheets actions={act} monitors={monitors.data ?? []} />
