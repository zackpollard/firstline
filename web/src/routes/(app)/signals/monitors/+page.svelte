<script lang="ts">
	import BookOpen from '@lucide/svelte/icons/book-open';
	import KeyRound from '@lucide/svelte/icons/key-round';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Play from '@lucide/svelte/icons/play';
	import Plus from '@lucide/svelte/icons/plus';
	import Power from '@lucide/svelte/icons/power';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { resolve } from '$app/paths';
	import { api, call, type Monitor } from '#lib/api/index.ts';
	import { loadChecks } from '#lib/config/load.ts';
	import { kinds, switched, target, type Kind } from '#lib/config/monitors.ts';
	import { names, resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		confirm,
		Empty,
		Loadable,
		Managed,
		Menu,
		PageTitle,
		Section,
		Sheet,
		Status,
		Table,
		Time,
		toast,
		type MenuItem
	} from '#lib/ui/index.ts';
	import HeartbeatSetup from './HeartbeatSetup.svelte';
	import MonitorForm from './MonitorForm.svelte';

	const monitors = resource((signal) => call(api.GET('/api/v1/monitors', { signal })), {
		on: ['check.changed', 'settings.changed'],
		every: 2_000
	});
	const checks = loadChecks();

	let adding = $state(false);
	let editing = $state.raw<Monitor>();
	let setup = $state.raw<{ id: string; url?: string }>();
	const setupMonitor = $derived(monitors.data?.find((m) => m.id === setup?.id));

	const kindName = (kind: Kind) => kinds.find((k) => k.value === kind)!.label;
	const checkOf = $derived((m: Monitor) => checks.data?.find((c) => c.id === m.checkId));
	const at = (id: string) => ({ params: { path: { id } } });
	const reload = () => Promise.all([monitors.refresh(), checks.refresh()]);

	async function runNow(monitor: Monitor) {
		const ran = await call(api.POST('/api/v1/monitors/{id}/run', at(monitor.id)));
		await reload();
		if (ran.runnerId) toast.ok(`The runner of ${monitor.name} will check it in a moment.`);
		else if (ran.lastError) toast.error(`${monitor.name} failed: ${visible(ran.lastError)}`);
		else toast.ok(`${monitor.name} is fine${ran.lastLatencyMs === null ? '' : `, and answered in ${ran.lastLatencyMs} ms`}.`);
	}
	async function replaceAddress(monitor: Monitor) {
		let url = '';
		const done = await confirm({
			title: `Replace the address of ${monitor.name}?`,
			body: 'The old one stops working at once. The job has to call the new one before its next report is due.',
			action: 'Replace address',
			danger: true,
			run: async () => ({ url } = await call(api.POST('/api/v1/monitors/{id}/rotate', at(monitor.id))))
		});
		if (!done) return;
		setup = { id: monitor.id, url };
		await monitors.refresh();
	}
	async function turn(monitor: Monitor) {
		const enabled = !monitor.enabled;
		await call(api.PUT('/api/v1/monitors/{id}', { ...at(monitor.id), body: switched(monitor, enabled) }));
		await reload();
		toast.ok(enabled ? `${monitor.name} is on.` : `${monitor.name} is off. Its check is unknown until you turn it on again.`);
	}
	async function remove(monitor: Monitor) {
		const gone = await confirm({
			title: `Delete ${monitor.name}?`,
			body: `Its check and history are deleted too. This can't be undone.${monitor.kind === 'heartbeat' ? ' Its address stops working, so take it out of the job as well.' : ''}`,
			action: 'Delete monitor',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/monitors/{id}', at(monitor.id)));
				await reload();
			}
		});
		if (gone) toast.ok(`${monitor.name} deleted.`);
	}

	const menu = (monitor: Monitor): (MenuItem | 'line')[] => {
		const managed = monitor.managed && 'It comes from your config files';
		const heartbeat = monitor.kind === 'heartbeat';
		return [
			heartbeat
				? { label: 'How it reports in', icon: BookOpen, run: () => (setup = { id: monitor.id }) }
				: {
						label: 'Check now',
						icon: Play,
						needs: 'responder',
						blocked: !monitor.enabled && "It's off",
						run: () => runNow(monitor)
					},
			{ label: 'Edit', icon: Pencil, needs: 'admin', blocked: managed, run: () => (editing = monitor) },
			...(heartbeat
				? [
						{
							label: 'Replace the address',
							icon: KeyRound,
							needs: 'admin' as const,
							blocked: managed,
							run: () => replaceAddress(monitor)
						}
					]
				: []),
			{
				label: monitor.enabled ? 'Turn off' : 'Turn on',
				icon: Power,
				needs: 'admin',
				blocked: managed,
				run: () => turn(monitor)
			},
			...(session.can('admin')
				? (['line', { label: 'Delete', icon: Trash2, danger: true, blocked: managed, run: () => remove(monitor) }] as const)
				: [])
		];
	};
</script>

<PageTitle title="Monitors · Signals" />

{#snippet name(monitor: Monitor)}
	<span class="font-semibold">{monitor.name}</span>
	{#if monitor.managed}<Managed />{/if}
	<span class="block font-mono text-sm font-normal break-all text-ink-2">
		{#if monitor.kind === 'heartbeat'}<span class="font-sans">{target(monitor)}</span>{:else}{visible(target(monitor))}{/if}
	</span>
{/snippet}
{#snippet kind(monitor: Monitor)}{kindName(monitor.kind)}{/snippet}
{#snippet state(monitor: Monitor)}
	{const check = $derived(checkOf(monitor))}
	{#if !monitor.enabled}Off
	{:else if check}
		<Status group="checkState" value={check.state} label={check.state === 'unknown' ? 'Waiting' : undefined} />
		{#if monitor.lastError}<span class="block text-sm break-words text-ink-2">{visible(monitor.lastError)}</span>{/if}
	{/if}
{/snippet}
{#snippet last(monitor: Monitor)}
	{#if monitor.lastRunAt}<Time at={monitor.lastRunAt} />{#if monitor.lastLatencyMs !== null && monitor.enabled}<span
				class="figures text-ink-2"
			>
				, {monitor.lastLatencyMs} ms
			</span>{/if}
	{:else if monitor.kind === 'heartbeat'}
		<button type="button" class="link font-semibold" onclick={() => (setup = { id: monitor.id })}>
			Never, see how it reports in
		</button>
	{:else}Not yet{/if}
{/snippet}
{#snippet component(monitor: Monitor)}
	{const id = $derived(checkOf(monitor)?.componentId)}
	{#if id}<a href={resolve(`components/${id}`)} class="link">
			{names.component(id)}
		</a>{:else}None{/if}
{/snippet}
{#snippet add()}
	{#if session.can('admin')}<Button look="primary" icon={Plus} onclick={() => void (adding = true)}>Add a monitor</Button>{/if}
{/snippet}
{#snippet more(monitor: Monitor)}<Menu label="More for {monitor.name}" items={menu(monitor)} />{/snippet}

<Section
	title="Monitors"
	count={monitors.data?.length || undefined}
	help="What Firstline checks by itself. A few are enough: one that your other monitoring is alive, and whatever nothing else watches."
>
	{#snippet actions()}{#if monitors.data?.length}{@render add()}{/if}{/snippet}
	<Loadable from={monitors}>
		{#snippet children(list)}
			{#if list.length}
				<Table
					rows={list}
					key={(m) => m.id}
					label="Monitors"
					dimmed={(m) => !m.enabled}
					actions={more}
					columns={[
						{ label: 'Monitor', cell: name, sort: (m) => m.name },
						{ label: 'Kind', cell: kind, sort: (m) => kindName(m.kind) },
						{ label: 'State', cell: state, sort: (m) => checkOf(m)?.state ?? '' },
						{ label: 'Last result', cell: last, sort: (m) => m.lastRunAt ?? '' },
						{ label: 'Belongs to', cell: component }
					]}
				/>
			{:else}
				<Empty title="No monitors yet">
					Start with a heartbeat that your other monitoring calls every minute. Then you hear about it when the thing that watches
					everything stops.
					{#snippet actions()}{@render add()}{/snippet}
				</Empty>
			{/if}
		{/snippet}
	</Loadable>
</Section>

<Sheet bind:open={adding} title="Add a monitor">
	<MonitorForm
		ondone={async (made) => {
			await reload();
			adding = false;
			if (made?.url) setup = { id: made.monitor.id, url: made.url };
		}}
		oncancel={() => (adding = false)}
	/>
</Sheet>
<Sheet bind:open={() => !!editing, (open) => !open && (editing = undefined)} title="Edit {editing?.name ?? ''}">
	{#if editing}
		<MonitorForm
			monitor={editing}
			ondone={() => {
				editing = undefined;
				void reload();
			}}
			oncancel={() => (editing = undefined)}
		/>
	{/if}
</Sheet>
<Sheet
	bind:open={() => !!setupMonitor, (open) => !open && (setup = undefined)}
	title="How {setupMonitor?.name ?? 'it'} reports in"
	size="wide"
>
	{#if setupMonitor}
		<HeartbeatSetup
			monitor={setupMonitor}
			url={setup?.url}
			onreplace={() => replaceAddress(setupMonitor)}
			onclose={() => (setup = undefined)}
		/>
	{/if}
</Sheet>
