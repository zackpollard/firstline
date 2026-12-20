<script lang="ts">
	import Copy from '@lucide/svelte/icons/copy';
	import Pencil from '@lucide/svelte/icons/pencil';
	import X from '@lucide/svelte/icons/x';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, call, type Update } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import ComponentLine from '#lib/config/ComponentLine.svelte';
	import { loadChecks, loadMaintenance } from '#lib/config/load.ts';
	import PrivateWarning from '#lib/parts/PrivateWarning.svelte';
	import { alongside, standing, timeRange } from '#lib/config/schedule.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { compareTimes, dayName, visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		Facts,
		Field,
		Form,
		form,
		Loadable,
		Markdown,
		Menu,
		PageHeader,
		Person,
		Section,
		Sheet,
		Status,
		Textarea,
		Time,
		toast,
		Who
	} from '#lib/ui/index.ts';
	import { callOff, extend, finishNow } from '../actions.ts';
	import MaintenanceForm from '../MaintenanceForm.svelte';
	import Progress from '../Progress.svelte';
	import CorrectUpdate from './CorrectUpdate.svelte';
	import StartDialog from './StartDialog.svelte';

	const id = $derived(page.params['id']!);
	const detail = resource((signal) => call(api.GET('/api/v1/maintenance/{id}', { params: { path: { id } }, signal })), {
		on: ['maintenance.changed', 'update.posted']
	});
	const others = loadMaintenance();
	const checks = loadChecks();

	let editing = $state(false);
	let again = $state(false);
	let starting = $state(false);
	let correcting = $state.raw<Update>();

	const components = $derived(shared.components.data ?? []);
	const held = $derived((checks.data ?? []).filter((c) => c.suppressedBy === id && c.state === 'firing' && !c.muted));
	const after = async (happened: boolean) => {
		if (happened) await detail.refresh();
	};

	const post = form({ body: '' }, async (body) => {
		await call(api.POST('/api/v1/maintenance/{id}/updates', { params: { path: { id } }, body }));
		toast.ok('Posted. Visitors see it now.');
		post.reset({ body: '' });
		await detail.refresh();
	});
</script>

<!-- Without this, a link to something that's gone would lead to a page with no heading and no way back. -->
{#if detail.error && !detail.data}
	<PageHeader title="Maintenance window" back={{ href: resolve('maintenance'), label: 'Maintenance' }} />
{/if}
<Loadable from={detail} rows={6}>
	{#snippet children({ maintenance: window, updates })}
		{const dragged = $derived(alongside(components, window.componentIds))}
		{const over = $derived(window.status === 'completed' || window.status === 'cancelled')}

		{#snippet actions()}
			{#if window.status === 'scheduled'}
				<Button look="primary" needs="responder" onclick={() => void (starting = true)}>Start now</Button>
			{:else if window.status === 'active'}
				<Button look="primary" needs="responder" onclick={() => void finishNow(window, held).then(after)}>Finish now</Button>
			{:else}
				<Button icon={Copy} needs="responder" onclick={() => void (again = true)}>Plan it again</Button>
			{/if}
			{#if !over}
				<Button icon={Pencil} needs="responder" onclick={() => void (editing = true)}>Edit</Button>
			{/if}
			{#if window.status === 'scheduled'}
				<Menu
					label="More for {window.title}"
					items={[
						{ label: 'Plan it again', icon: Copy, needs: 'responder', run: () => (again = true) },
						'line',
						{
							label: 'Call it off',
							icon: X,
							danger: true,
							needs: 'responder',
							run: async () => after(await callOff(window))
						}
					]}
				/>
			{/if}
		{/snippet}

		<PageHeader title={window.title} back={{ href: resolve('maintenance'), label: 'Maintenance' }} {actions}>
			<p class="flex flex-wrap items-center gap-x-4 gap-y-2">
				<Status group="maintenanceStatus" value={window.status} look="chip" />
				<span class="text-ink-2">
					{dayName(window.startsAt, slowClock.now)}, <span class="figures">{timeRange(window)}</span>.
					{window.status === 'active' ? '' : `${standing(window, slowClock.now)}.`}
				</span>
			</p>
		</PageHeader>

		{#if window.status === 'active'}
			<div class="mb-9">
				<Progress {window} />
				{#if session.can('responder')}
					<div class="mt-3 flex flex-wrap items-center gap-2" role="group" aria-label="Give it more time">
						{#each [30, 60, 120] as minutes (minutes)}
							<Button
								size="small"
								needs="responder"
								onclick={async () => {
									await extend(window, minutes);
									await detail.refresh();
								}}
							>
								{minutes === 30 ? '30 minutes' : minutes === 60 ? '1 hour' : '2 hours'} longer
							</Button>
						{/each}
					</div>
				{/if}
			</div>
		{/if}

		{#snippet planner()}{#if window.createdBy}<Person id={window.createdBy} />{/if}{/snippet}
		{#snippet starts()}<Time at={window.startsAt} as="full" />{/snippet}
		{#snippet ends()}<Time at={window.endsAt} as="full" />{/snippet}
		{#snippet started()}{#if window.startedAt}<Time at={window.startedAt} as="full" />{/if}{/snippet}
		{#snippet completed()}{#if window.completedAt}<Time at={window.completedAt} as="full" />{/if}{/snippet}

		<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_21rem]">
			<div class="min-w-0 space-y-10">
				{#if window.description}
					<Section title="Details"><Markdown text={window.description} /></Section>
				{/if}

				<Section title="Updates" count={updates.length || undefined}>
					{#if !window.public}
						<p class="max-w-prose text-ink-2">
							It isn't announced on the status page, so there's nobody to tell.{window.status === 'scheduled'
								? ' Edit it if visitors should know.'
								: ''}
						</p>
					{:else}
						{#if !over && session.can('responder')}
							<Form of={post} submit="Post update" class="mb-7 max-w-2xl">
								<Field
									name="body"
									label={window.status === 'active' ? "Tell visitors how it's going" : 'Tell visitors more before it starts'}
									help="It's on the status page as soon as you post it. Markdown works."
								>
									<Textarea rows={3} bind:value={post.values.body} />
								</Field>
								<PrivateWarning text={post.values.body} />
							</Form>
						{/if}
						<ol class="border-t border-line">
							{#each updates.toSorted((a, b) => compareTimes(b.createdAt, a.createdAt)) as update (update.id)}
								<li class="border-b border-line py-3.5">
									<Markdown text={update.body} />
									<p class="mt-1 flex flex-wrap items-center gap-x-3 text-sm text-ink-2">
										<span>
											<Who actor={update.actor} />, <Time at={update.createdAt} />{update.editedAt ? ', corrected' : ''}
										</span>
										{#if session.can('responder') && update.actor.kind !== 'system'}
											<Button size="small" look="quiet" onclick={() => void (correcting = update)}>Correct it</Button>
										{/if}
									</p>
								</li>
							{:else}
								<li class="border-b border-line py-3.5 text-ink-2">
									{over ? 'Nothing was posted.' : "Nothing yet. Firstline says by itself when it starts and when it's complete."}
								</li>
							{/each}
						</ol>
					{/if}
				</Section>

				{#if window.status === 'active'}
					<Section
						title="Held back now"
						count={held.length || undefined}
						help="Checks that are failing and would count if this weren't planned."
					>
						<ul class="border-t border-line">
							{#each held as check (check.id)}
								<li class="flex flex-wrap items-baseline gap-x-4 border-b border-line py-2.5">
									<span class="font-semibold">{visible(check.name)}</span>
									<span class="text-ink-2">{visible(check.summary)}, <Time at={check.stateSince} as="lasting" /></span>
								</li>
							{:else}
								<li class="border-b border-line py-2.5 text-ink-2">None. Everything it affects reports that it's fine.</li>
							{/each}
						</ul>
					</Section>
				{/if}
			</div>

			<div class="min-w-0 space-y-10">
				<Section title="What it affects">
					<ul class="space-y-1.5">
						{#each components.filter((c) => window.componentIds.includes(c.id)) as component (component.id)}
							<li><ComponentLine {component} /></li>
						{/each}
					</ul>
					{#if dragged.length}
						<p class="mt-4 mb-1.5 text-ink-2">And what needs {window.componentIds.length === 1 ? 'it' : 'them'}</p>
						<ul class="space-y-1.5">
							{#each dragged as component (component.id)}<li><ComponentLine {component} /></li>{/each}
						</ul>
					{/if}
				</Section>
				<Section title="Plan">
					<Facts
						facts={[
							{ label: 'Starts', value: starts },
							{ label: 'Ends', value: ends },
							!!window.startedAt && { label: 'Started', value: started },
							!!window.completedAt && { label: window.status === 'cancelled' ? 'Called off' : 'Finished', value: completed },
							{ label: 'Status page', value: window.public ? 'Announced' : 'Not announced' },
							{ label: 'Planned by', value: planner }
						]}
					/>
				</Section>
			</div>
		</div>

		{#if starting}
			<StartDialog {window} ondone={() => detail.refresh()} onclose={() => (starting = false)} />
		{/if}
		<Sheet bind:open={editing} title="Edit {window.title}">
			<MaintenanceForm
				{window}
				others={others.data ?? []}
				ondone={() => {
					editing = false;
					void detail.refresh();
				}}
				oncancel={() => (editing = false)}
			/>
		</Sheet>
		<Sheet bind:open={again} title="Plan it again">
			<MaintenanceForm
				like={window}
				others={others.data ?? []}
				ondone={(made) => {
					again = false;
					void goto(resolve(`maintenance/${made.id}`));
				}}
				oncancel={() => (again = false)}
			/>
		</Sheet>
	{/snippet}
</Loadable>

{#if correcting}
	<CorrectUpdate update={correcting} ondone={() => detail.refresh()} onclose={() => (correcting = undefined)} />
{/if}
