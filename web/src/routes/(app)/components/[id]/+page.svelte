<script lang="ts">
	import Experience from './Experience.svelte';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Pin from '@lucide/svelte/icons/pin';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, call, type Check, type Component, type Incident } from '#lib/api/index.ts';
	import Branches from '#lib/config/Branches.svelte';
	import CheckSheet from '#lib/config/CheckSheet.svelte';
	import { byTrouble, effectiveImpact, whyIgnored } from '#lib/config/checks.ts';
	import { branches, reach } from '#lib/config/graph.ts';
	import { loadSources } from '#lib/config/load.ts';
	import { timeRange } from '#lib/config/schedule.ts';
	import UptimeDays from '#lib/config/UptimeDays.svelte';
	import { names, resource, shared } from '#lib/data/index.ts';
	import { compareTimes, dayName, duration, listed, plural, visible } from '#lib/format.ts';
	import MergedInto from '#lib/room/MergedInto.svelte';
	import { hit, was } from '#lib/room/affected.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		Empty,
		Facts,
		Loadable,
		Managed,
		Menu,
		Notice,
		PageHeader,
		Section,
		Sheet,
		Status,
		Table,
		Time,
		toast
	} from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';
	import ComponentForm from '../ComponentForm.svelte';
	import PinDialog from '../PinDialog.svelte';
	import { moveItems, removeComponent } from '../actions.ts';
	import AttachChecks from './AttachChecks.svelte';

	const id = $derived(page.params['id']!);
	const detail = resource((signal) => call(api.GET('/api/v1/components/{id}', { params: { path: { id } }, signal })), {
		on: ['component.status', 'components.changed', 'check.changed', 'incident.*', 'maintenance.changed'],
		when: (e) => e.type !== 'component.status' || e.objectId === id,
		every: 2_000
	});
	const sources = loadSources();
	const oncall = resource((signal) => call(api.GET('/api/v1/oncall', { signal })), { on: ['settings.changed'] });

	let editing = $state(false);
	let pinning = $state(false);
	let attaching = $state(false);
	let opened = $state<string>();

	const all = $derived(shared.components.data ?? []);
	const planned = $derived(
		(shared.overview.data?.maintenance ?? [])
			.filter((m) => m.componentIds.some((at) => at === id || reach(all, id, 'needs').some((c) => c.id === at)))
			.toSorted((a, b) => compareTimes(a.startsAt, b.startsAt))
	);

	const refresh = () => Promise.all([detail.refresh(), shared.components.refresh()]);

	async function unpin(component: Component) {
		await call(api.PUT('/api/v1/components/{id}/override', { params: { path: { id: component.id } }, body: { status: null } }));
		await refresh();
		toast.ok(`The pin is out. ${component.name} follows its checks again.`);
	}
</script>

{#snippet checkName(check: Check)}
	<button type="button" class="link text-left font-semibold" onclick={() => (opened = check.id)}>
		{visible(check.name)}
	</button>
	{#if check.summary && check.state !== 'ok'}
		<span class="block text-sm font-normal break-words text-ink-2">{visible(check.summary)}</span>
	{/if}
{/snippet}
{#snippet checkState(check: Check)}
	<Status group="checkState" value={check.state} />
	{#if check.state === 'firing' && whyIgnored(check)}<span class="text-sm">({whyIgnored(check)?.toLowerCase()})</span>{/if}
{/snippet}
{#snippet checkSince(check: Check)}<Time at={check.stateSince} />{/snippet}
{#snippet checkSource(check: Check)}{sources.data?.find((s) => s.id === check.sourceId)?.name ?? '…'}{/snippet}
{#snippet checkImpact(check: Check)}{word('impact', effectiveImpact(check)).label}{/snippet}

{#snippet incidentTitle(incident: Incident)}
	<a href={resolve(`incidents/${incident.number}`)} class="link font-semibold">
		#{incident.number}
		{incident.title}
	</a>
	{#if incident.mergedInto}<p class="text-sm text-ink-2"><MergedInto into={incident.mergedInto} /></p>{/if}
{/snippet}
{#snippet incidentImpact(incident: Incident)}
	{const part = $derived(incident.components.find((c) => c.componentId === id))}
	{#if part}<Status
			group="impact"
			value={hit(part)}
			label={part.recoveredAt ? was(part) : word('impact', part.impact).label}
		/>{/if}
{/snippet}
{#snippet incidentWhen(incident: Incident)}<Time at={incident.openedAt} />{/snippet}
{#snippet incidentLength(incident: Incident)}
	{incident.resolvedAt ? duration(Date.parse(incident.resolvedAt) - Date.parse(incident.openedAt)) : 'Still open'}
{/snippet}

<!-- Without this, a link to something that's gone would lead to a page with no heading and no way back. -->
{#if detail.error && !detail.data}
	<PageHeader title="Component" back={{ href: resolve('components'), label: 'Components' }} />
{/if}
<Loadable from={detail} rows={8}>
	{#snippet children({ component, checks, incidents, runbooks, uptime, experience })}
		{const needs = $derived(branches(all, component.id, 'needs'))}
		{const breaks = $derived(branches(all, component.id, 'breaks'))}
		{const down = $derived(reach(all, component.id, 'breaks'))}
		{const visitors = $derived(down.filter((c) => c.public).length)}
		{const open = $derived(incidents.filter((i) => i.status !== 'resolved'))}

		{#snippet actions()}
			<Button icon={Pin} needs="responder" onclick={() => void (pinning = true)}>
				{component.overrideStatus ? 'Change the pin' : 'Pin a status'}
			</Button>
			{#if session.can('admin')}
				{#if !component.managed}<Button icon={Pencil} onclick={() => void (editing = true)}>Edit</Button>{/if}
				<Menu
					label="More for {component.name}"
					items={[
						...moveItems(component),
						'line',
						{
							label: 'Delete',
							icon: Trash2,
							danger: true,
							blocked: component.managed && 'It comes from your config files',
							run: async () => {
								if (await removeComponent(component)) await goto(resolve('components'));
							}
						}
					]}
				/>
			{/if}
		{/snippet}
		{#snippet group()}{shared.groups.data?.find((g) => g.id === component.groupId)?.name ?? 'None'}{/snippet}
		{#snippet host()}
			{const runner = $derived(shared.runners.data?.find((r) => r.id === component.runnerId))}
			{#if component.runnerId}<a href={resolve('responder/runners')} class="link">
					{names.runner(component.runnerId)}
				</a>{#if runner && !runner.online}, offline{/if}{/if}
		{/snippet}
		{#snippet escalation()}
			{const policy = $derived(oncall.data?.policies.find((p) => p.id === component.escalationPolicyId))}
			<a href={resolve('on-call/escalation')} class="link">
				{component.escalationPolicyId ? (policy?.name ?? 'Its own policy') : 'The default policy'}
			</a>
		{/snippet}
		{#snippet slug()}<span class="font-mono text-sm">{component.slug}</span>{/snippet}

		<PageHeader
			title={component.name}
			lede={component.description}
			back={{ href: resolve('components'), label: 'Components' }}
			{actions}
		>
			<p class="flex flex-wrap items-center gap-x-4 gap-y-2">
				<Status group="componentStatus" value={component.status} look="chip" />
				<span class="text-ink-2"><Time at={component.statusSince} as="lasting" /></span>
			</p>
		</PageHeader>

		<div class="mb-9 space-y-3 empty:hidden">
			{#if component.managed}<Managed look="notice" />{/if}
			{#if component.overrideStatus}
				<Notice title="Pinned to {word('componentStatus', component.overrideStatus).label.toLowerCase()} by hand">
					{#if component.overrideReason}“{component.overrideReason}”{' '}{/if}Its checks don't change it while it's pinned.
					{#snippet actions()}
						<Button size="small" needs="responder" onclick={() => unpin(component)}>Remove the pin</Button>
					{/snippet}
				</Notice>
			{/if}
			{#each open as incident (incident.id)}
				<Notice tone={incident.components.find((c) => c.componentId === id)?.impact === 'outage' ? 'bad' : 'warn'}>
					<a href={resolve(`incidents/${incident.number}`)} class="link font-semibold">
						#{incident.number}
						{incident.title}
					</a>
					<span class="text-ink-2">is open, {word('incidentStatus', incident.status).label.toLowerCase()}</span>
				</Notice>
			{/each}
			{#each planned as window (window.id)}
				<Notice>
					<a href={resolve(`maintenance/${window.id}`)} class="link font-semibold">{window.title}</a>
					<span class="text-ink-2">
						{#if window.status === 'active'}is under way until <Time at={window.endsAt} as="clock" />{:else}is planned: {dayName(
								window.startsAt
							)}, {timeRange(window)}{/if}{#if !window.componentIds.includes(id)}, on {listed(
								window.componentIds.map((at) => names.component(at))
							)}{/if}
					</span>
				</Notice>
			{/each}
		</div>

		<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_21rem]">
			<div class="min-w-0 space-y-10">
				<Section title="Uptime">
					{#key component.id}<UptimeDays {uptime} />{/key}
				</Section>

				<Section title="Checks" count={checks.length}>
					{#snippet actions()}
						{#if session.can('admin') && checks.length}
							<Button size="small" icon={Plus} onclick={() => void (attaching = true)}>Add checks</Button>
						{/if}
					{/snippet}
					{#if checks.length}
						<Table
							rows={byTrouble(checks)}
							key={(c) => c.id}
							label="Checks of {component.name}"
							dimmed={(c) => c.muted}
							columns={[
								{ label: 'Check', cell: checkName, sort: (c) => c.name },
								{ label: 'State', cell: checkState, sort: (c) => c.state },
								{ label: 'Since', cell: checkSince, sort: (c) => c.stateSince },
								{ label: 'When it fires', cell: checkImpact, sort: effectiveImpact },
								{ label: 'Source', cell: checkSource, narrow: 'all' }
							]}
						/>
					{:else}
						<Empty title="Nothing watches it yet">
							Its status can only change by hand until a check belongs to it.
							{#snippet actions()}
								{#if session.can('admin')}<Button icon={Plus} onclick={() => void (attaching = true)}>Add checks</Button>{/if}
							{/snippet}
						</Empty>
					{/if}
				</Section>

				<Section title="Incidents" count={incidents.length || undefined}>
					{#if incidents.length}
						<Table
							rows={incidents}
							key={(i) => i.id}
							label="Incidents with {component.name}"
							columns={[
								{ label: 'Incident', cell: incidentTitle },
								{ label: 'Here', cell: incidentImpact },
								{ label: 'Opened', cell: incidentWhen },
								{ label: 'Lasted', cell: incidentLength }
							]}
						/>
						{#if incidents.length >= 20}<p class="mt-3 text-sm text-ink-2">These are the latest 20.</p>{/if}
					{:else}
						<Empty title="No incidents so far" tone="ok" />
					{/if}
				</Section>
			</div>

			<div class="min-w-0 space-y-10">
				<Section title="If it goes down">
					{#if breaks.length}
						<p class="mb-1.5 text-ink-2">
							{plural(down.length, 'component')}
							{down.length === 1 ? 'goes' : 'go'} with it, {visitors === down.length
								? `and visitors see ${down.length === 1 ? 'it' : 'them all'}`
								: visitors
									? `and visitors see ${visitors} of them`
									: 'none of them public'}.
						</p>
						<Branches branches={breaks} label="Goes down with {component.name}" />
					{:else}<p class="text-ink-2">Nothing else needs it.</p>{/if}
				</Section>
				<Section title="It needs">
					{#if needs.length}<Branches branches={needs} label="What {component.name} needs" />
					{:else}<p class="text-ink-2">
							Nothing here. {#if session.can('admin') && !component.managed}If it lives on a host that's also a component,
								<button type="button" class="link font-semibold" onclick={() => (editing = true)}> say so </button>.{/if}
						</p>{/if}
				</Section>
				<Section title="Runbooks">
					{#if runbooks.length}
						<ul class="space-y-1.5">
							{#each runbooks as runbook (runbook.id)}
								<li>
									<a href={resolve(`runbooks/${runbook.id}`)} class="link">
										{runbook.title}
									</a>
								</li>
							{/each}
						</ul>
					{:else}
						<p class="text-ink-2">None, so the responder starts from nothing when this breaks.</p>
					{/if}
					<Button size="small" class="mt-3" needs="responder" href="{resolve('runbooks/new')}?component={component.slug}">
						Write a runbook for it
					</Button>
				</Section>
				{const memories = $derived(shared.memories.data?.filter((m) => m.components.includes(component.slug)) ?? [])}
				<Experience versions={experience ?? []} {id} {runbooks} refresh={() => detail.refresh()} />

				<Section title="Memories" count={memories.length || undefined}>
					{#if memories.length}<ul class="space-y-2 wrap-anywhere">
							{#each memories as m (m.id)}<li>
									<a class="link" href={resolve(`memory/${m.id}`)}>{visible(m.title)}</a>{#if m.status === 'unconfirmed'}
										<span class="text-sm text-ink-2">Not confirmed yet</span>{/if}
								</li>{/each}
						</ul>{/if}
					<Button size="small" class="mt-3" needs="responder" href="{resolve('memory/new')}?component={component.slug}">
						Write a memory for it
					</Button>
				</Section>
				<Section title="Details">
					<Facts
						facts={[
							{ label: 'Group', value: group },
							{ label: 'Status page', value: component.public ? 'Shown' : 'Not shown' },
							{ label: 'Critical', value: component.critical ? 'Yes' : 'No' },
							{ label: 'Pages', value: component.alwaysPage ? 'At any hour' : 'By the usual rules' },
							{ label: 'Escalation', value: escalation },
							!!component.runnerId && { label: 'Host', value: host },
							{ label: 'Short name', value: slug }
						]}
					/>
				</Section>
			</div>
		</div>

		{const openCheck = $derived(checks.find((c) => c.id === opened))}
		{#if openCheck}
			{#key openCheck.id}
				<CheckSheet check={openCheck} sources={sources.data ?? []} onclose={() => (opened = undefined)} onchange={refresh} />
			{/key}
		{/if}
		{#if pinning}<PinDialog bind:open={pinning} {component} ondone={refresh} />{/if}
		{#if attaching}<AttachChecks bind:open={attaching} {component} sources={sources.data ?? []} ondone={refresh} />{/if}
		<Sheet bind:open={editing} title="Edit {component.name}">
			<ComponentForm
				{component}
				ondone={() => {
					editing = false;
					void detail.refresh();
				}}
				oncancel={() => (editing = false)}
			/>
		</Sheet>
	{/snippet}
</Loadable>
