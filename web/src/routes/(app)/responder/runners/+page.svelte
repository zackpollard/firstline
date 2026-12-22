<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import { api, call, type Runner, type RunnerToken } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { listed, plural } from '#lib/format.ts';
	import RunnerState from '#lib/people/RunnerState.svelte';
	import { toolsOf } from '#lib/requests/runners.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		confirm,
		Empty,
		Loadable,
		Menu,
		Notice,
		PageTitle,
		Person,
		Section,
		Sheet,
		Table,
		Time,
		toast
	} from '#lib/ui/index.ts';
	import { words } from '#lib/words.ts';
	import EnrolDialog from './EnrolDialog.svelte';
	import RunnerDetails from './RunnerDetails.svelte';

	const admin = session.can('admin');
	const tokens = resource(
		(signal) => (admin ? call(api.GET('/api/v1/runner-tokens', { signal })) : Promise.resolve([] as RunnerToken[])),
		{ on: ['runner.changed'] }
	);
	const waiting = $derived((tokens.data ?? []).filter((t) => !t.usedAt && Date.parse(t.expiresAt) > slowClock.now));

	let enrolling = $state(false);
	let details = $state(false);
	let shown = $state<string>();
	const runner = $derived(shared.runners.data?.find((r) => r.id === shown));
	function show(r: Runner) {
		shown = r.id;
		details = true;
	}

	const kinds = (r: Runner) =>
		(['operate', 'write', 'dangerous'] as const)
			.filter((kind) => toolsOf(r).some((t) => t.class === kind))
			.map((kind) => words.toolClass[kind].label.toLowerCase());

	/** What nothing checks any more once a runner is gone. */
	async function unchecked(r: Runner): Promise<string[]> {
		const count = (await call(api.GET('/api/v1/monitors'))).filter((m) => m.runnerId === r.id).length;
		if (!count) return [];
		return [
			`${plural(count, 'monitor')} ${count === 1 ? 'checks' : 'check'} from there. Nothing does that any more until you choose another place for ${count === 1 ? 'it' : 'them'}.`
		];
	}

	const cutOff = async (r: Runner) =>
		confirm({
			title: `Cut off ${r.name} for good?`,
			effects: [
				...(await unchecked(r)),
				"The responder can't look at anything or act there any more, also during an incident.",
				"The runner can't come back with its old key. To use the host again, enrol it as new."
			],
			action: 'Cut off',
			danger: true,
			run: async () => {
				await call(api.POST('/api/v1/runners/{id}/revoke', { params: { path: { id: r.id } } }));
				toast.ok(`${r.name} is cut off. You can stop the runner on that host now.`);
				await shared.runners.refresh();
			}
		});
	const remove = async (r: Runner) =>
		confirm({
			title: `Remove ${r.name} from the list?`,
			effects: [
				...(await unchecked(r)),
				...(r.revokedAt ? [] : ["It's cut off too, if it's still connected."]),
				'What it did stays in the log, without its name. The name is free to use again.'
			],
			action: 'Remove host',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/runners/{id}', { params: { path: { id: r.id } } }));
				toast.ok(`${r.name} removed.`);
				await shared.runners.refresh();
			}
		});
	const withdraw = (t: RunnerToken) =>
		confirm({
			title: `Withdraw the command for ${t.name}?`,
			body: 'Whoever has it can no longer connect a host with it. A host that is connected already stays.',
			action: 'Withdraw command',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/runner-tokens/{id}', { params: { path: { id: t.id } } })).finally(() => tokens.refresh());
				toast.ok(`The command for ${t.name} doesn't work any more.`);
			}
		});
</script>

{#snippet name(r: Runner)}
	<button type="button" class="link font-semibold" onclick={() => show(r)}>
		{r.name}
	</button>
{/snippet}
{#snippet state(r: Runner)}<RunnerState runner={r} seen />{/snippet}
{#snippet can(r: Runner)}
	{#if toolsOf(r).length}{plural(toolsOf(r).length, 'tool')}<span class="text-ink-2">
			, {kinds(r).length ? `some ${listed(kinds(r))}` : 'all only read'}
		</span>{:else}<span class="text-ink-2">None</span>{/if}
{/snippet}
{#snippet system(r: Runner)}<span class="text-ink-2">{r.version}, {r.os} {r.arch}</span>{/snippet}
{#snippet more(r: Runner)}
	<Menu
		label="More for {r.name}"
		items={[
			{ label: 'Details and tools', run: () => show(r) },
			...(admin
				? ([
						'line',
						...(r.revokedAt ? [] : [{ label: 'Cut off', danger: true, run: () => cutOff(r) }]),
						{ label: 'Remove', danger: true, run: () => remove(r) }
					] as const)
				: [])
		]}
	/>
{/snippet}
{#snippet enrol()}<Button look="primary" icon={Plus} onclick={() => void (enrolling = true)}>Enrol a host</Button>{/snippet}

{#snippet tokenName(t: RunnerToken)}{t.name}{/snippet}
{#snippet tokenUntil(t: RunnerToken)}<Time at={t.expiresAt} />{/snippet}
{#snippet tokenBy(t: RunnerToken)}<Person id={t.createdBy} />{/snippet}
{#snippet tokenEnd(t: RunnerToken)}
	<Button size="small" aria-label="Withdraw the command for {t.name}" onclick={() => withdraw(t)}>Withdraw</Button>
{/snippet}

<PageTitle title="Runners · Responder" />
<Loadable from={shared.runners}>
	{#snippet children(runners)}
		{const offline = $derived(runners.filter((r) => !r.online && !r.revokedAt))}
		<div class="space-y-10">
			<Section
				title="Hosts"
				help="Each host runs a small program, a runner, that connects to Firstline and does what it's asked there."
			>
				{#snippet actions()}{#if admin && runners.length}{@render enrol()}{/if}{/snippet}
				{#if offline.length}
					<Notice
						tone="warn"
						class="mb-5"
						title="{listed(offline.map((r) => r.name))} {offline.length === 1 ? 'is' : 'are'} offline"
					>
						The responder can't look at anything there, and nothing checks the monitors that need it. Check that the host is up
						and that its runner is running.
					</Notice>
				{/if}
				{#if runners.length}
					<Table
						label="Hosts"
						rows={runners}
						key={(r) => r.id}
						dimmed={(r) => !!r.revokedAt}
						actions={more}
						columns={[
							{ label: 'Host', cell: name, sort: (r) => r.name },
							{ label: 'State', cell: state, sort: (r) => (r.revokedAt ? 2 : Number(!r.online)) },
							{ label: 'Tools', cell: can, sort: (r) => toolsOf(r).length },
							{ label: 'Runner', cell: system, sort: (r) => r.version }
						]}
					/>
				{:else}
					<Empty title="No hosts yet">
						Without one the responder can't see your containers, logs or disks, only what alerts tell it. Enrolling a host takes
						one command.
						{#snippet actions()}{#if admin}{@render enrol()}{/if}{/snippet}
					</Empty>
				{/if}
			</Section>

			{#if waiting.length}
				<Section
					title="Waiting to connect"
					help="Commands that were made and not used yet. They stop working by themselves. Withdraw one that got into the wrong hands."
				>
					<Table
						label="Waiting to connect"
						rows={waiting}
						key={(t) => t.id}
						actions={tokenEnd}
						columns={[
							{ label: 'Host', cell: tokenName, class: 'font-semibold' },
							{ label: 'Works until', cell: tokenUntil },
							{ label: 'Made by', cell: tokenBy }
						]}
					/>
				</Section>
			{/if}
		</div>
	{/snippet}
</Loadable>

<EnrolDialog bind:open={enrolling} onchanged={() => tokens.refresh()} />
{#if runner}
	<Sheet bind:open={details} title={runner.name}><RunnerDetails {runner} /></Sheet>
{/if}
