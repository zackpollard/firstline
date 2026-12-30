<!--
  One check: what its source said, and what that means here. Admins can change the meaning; everyone
  else reads it. Used by the list of checks and by a component's page.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import { api, call, type Check, type Source } from '#lib/api/index.ts';
	import { names, resource, shared } from '#lib/data/index.ts';
	import { spokenDuration, visible, webLink } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		confirm,
		DurationInput,
		Facts,
		Field,
		Form,
		form,
		Input,
		Loadable,
		LogBlock,
		Managed,
		Markdown,
		Picker,
		Select,
		Sheet,
		Status,
		Switch,
		Time,
		toast
	} from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';
	import { checkEdit, effectiveImpact, likelyComponent, problemOf, whyIgnored } from './checks.ts';
	import { patternFor } from './rules.ts';

	interface Props {
		check: Check;
		sources: readonly Source[];
		onclose: () => void;
		/** Called after something changed, to load the list again. */
		onchange: () => Promise<unknown>;
	}
	let { check, sources, onclose, onchange }: Props = $props();

	const admin = $derived(session.can('admin'));
	const source = $derived(sources.find((s) => s.id === check.sourceId));
	const ignored = $derived(check.state === 'firing' ? whyIgnored(check) : undefined);
	const likely = $derived(check.componentId ? undefined : likelyComponent(check, shared.components.data ?? []));
	/** Firstline's own check says which monitor it's for, and so does the one of its certificate. */
	const monitorId = $derived(source?.kind === 'builtin' ? /^mon_[^:]+/.exec(check.externalKey)?.[0] : undefined);
	/** A problem an app reported about itself: the app report behind it, and the row that is this check. */
	const problem = $derived(problemOf(check));
	const monitors = resource((signal) => (problem ? call(api.GET('/api/v1/monitors', { signal })) : Promise.resolve([])), {
		on: ['check.changed', 'settings.changed']
	});
	const problems = resource(
		(signal) =>
			problem
				? call(api.GET('/api/v1/monitors/{id}/problems', { params: { path: { id: problem.monitorId } }, signal }))
				: Promise.resolve([]),
		{ on: ['check.changed'] }
	);
	const report = $derived(problem ? monitors.data?.find((m) => m.id === problem.monitorId) : undefined);
	const row = $derived(problem ? problems.data?.find((p) => p.checkId === check.id) : undefined);
	const help = $derived(report?.config.help?.trim() ? report.config.help : '');
	const usualGrace = $derived(shared.settings.data?.correlation.graceSeconds);

	// Open on one check: the sheet is made anew for another.
	const id = untrack(() => check.id);
	const alerts = resource((signal) => call(api.GET('/api/v1/checks/{id}/alerts', { params: { path: { id } }, signal })), {
		on: ['check.changed'],
		when: (e) => e.objectId === id
	});

	const start = untrack(() => ({
		name: check.name,
		componentId: check.componentId,
		impact: check.impact ?? ('source' as const),
		graceSeconds: check.graceSeconds,
		muted: check.muted
	}));
	const it = form(start, async (values) => {
		const edit = checkEdit(start, values);
		if (!Object.keys(edit).length) return;
		await call(api.PATCH('/api/v1/checks', { body: { ids: [id], edit } }));
		toast.ok(`${values.name} saved.`);
		await onchange();
	});

	async function backToRules() {
		await call(api.PATCH('/api/v1/checks', { body: { ids: [id], edit: { configured: false } } }));
		toast.ok(`The rules decide about ${check.name} again.`);
		await onchange();
		onclose();
	}

	async function forget() {
		const gone = await confirm({
			title: `Forget ${check.name}?`,
			body: `Its history and settings are deleted. If ${source?.name ?? 'its source'} mentions it again, it comes back as a new check and the rules decide where it belongs.`,
			action: 'Forget check',
			danger: true,
			run: () => call(api.DELETE('/api/v1/checks/{id}', { params: { path: { id } } }))
		});
		if (!gone) return;
		await onchange();
		onclose();
	}
</script>

{#snippet from()}
	{const link = $derived(webLink(check.url))}
	{source?.name ?? '…'}{#if link}, <a href={link} target="_blank" rel="noopener noreferrer" class="link break-all">
			{visible(new URL(link).host)}
		</a>{/if}
{/snippet}
{#snippet said()}<span class="break-words">{visible(check.summary || 'Nothing')}</span>{/snippet}
{#snippet since()}<Time at={check.stateSince} />{/snippet}
{#snippet heard()}<Time at={check.lastSeenAt} />{/snippet}
{#snippet labelList()}
	<span class="font-mono text-sm break-words">
		{Object.entries(check.labels)
			.map(([name, value]) => visible(`${name}=${value}`))
			.join('  ')}
	</span>
{/snippet}
{#snippet monitor()}<a href={resolve(`signals/monitors/${monitorId}`)} class="link">Its runs and response times</a>{/snippet}
{#snippet belongs()}
	{#if check.componentId}<a href={resolve(`components/${check.componentId}`)} class="link">
			{names.component(check.componentId)}
		</a>{:else}No component{/if}
{/snippet}
{#snippet incident()}
	{const open = $derived(shared.overview.data?.incidents.find((i) => i.id === check.incidentId))}
	<a href={resolve(`incidents/${open?.number ?? check.incidentId}`)} class="link">
		{open ? `#${open.number} ${open.title}` : 'An incident'}
	</a>
{/snippet}

<Sheet bind:open={() => true, (open) => !open && onclose()} title={visible(check.name)}>
	<div class="space-y-8">
		<div>
			<p class="mb-3 flex flex-wrap items-center gap-x-4 gap-y-1">
				<Status group="checkState" value={check.state} look="chip" />
				{#if ignored}<span class="text-ink-2">{ignored}, so it doesn't count</span>{/if}
			</p>
			<Facts
				facts={[
					{ label: 'Since', value: since },
					{ label: 'It said', value: said },
					{ label: 'Source', value: from },
					{ label: 'Last heard', value: heard },
					!!monitorId && { label: 'Monitor', value: monitor },
					Object.keys(check.labels).length > 0 && { label: 'Labels', value: labelList },
					!admin && { label: 'Belongs to', value: belongs },
					!admin && { label: 'Counts as', value: word('impact', effectiveImpact(check)).label },
					!!check.incidentId && { label: 'Part of', value: incident }
				]}
			/>
		</div>

		{#if problem}
			{const more = $derived(row?.link ? webLink(row.link) : undefined)}
			<div>
				{#if help}
					<h3 class="mb-1 font-semibold">What to do about it</h3>
					<Markdown text={help} />
				{/if}
				<p class="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-ink-2">
					<a href={resolve(`signals/monitors/${problem.monitorId}`)} class="link">
						{report ? `The app report ${report.name}` : 'Its app report'}
					</a>
					{#if more}<a href={more} target="_blank" rel="noopener noreferrer" class="link">Read more</a>{/if}
				</p>
			</div>
		{/if}

		{#if admin}
			<div class="border-t-2 border-ink pt-4">
				{#if check.managed}
					<div class="mb-5"><Managed look="notice" /></div>
				{/if}
				<Form of={it} submit="Save changes" ondone={onclose} oncancel={onclose}>
					{#if !check.managed}
						<Field name="edit.componentId" label="Component" optional>
							{#snippet help()}
								{#if likely && !it.values.componentId}
									By its name this looks like {likely.name}.
									<button type="button" class="link font-semibold" onclick={() => (it.values.componentId = likely.id)}>
										Choose {likely.name}
									</button>
								{:else}What it's part of. Without one, it can still open an incident that only you see.{/if}
							{/snippet}
							<Picker
								bind:value={it.values.componentId}
								options={(shared.components.data ?? []).map((c) => ({ value: c.id, label: c.name }))}
							/>
						</Field>
						<Field name="edit.impact" label="When it fires">
							<Select
								bind:value={it.values.impact}
								options={[
									{
										value: 'source',
										label: `Follow the source (now: ${word('impact', check.reportedImpact).label.toLowerCase()})`
									},
									{ value: 'outage', label: "It's an outage" },
									{ value: 'degraded', label: "It's degraded" },
									{ value: 'none', label: 'It has no impact' }
								]}
							/>
						</Field>
						<Field
							name="edit.graceSeconds"
							label="Wait before it counts"
							optional
							help="Short blips within this time open no incident.{usualGrace === undefined
								? ''
								: ` Empty means the usual ${spokenDuration(usualGrace)}.`}"
						>
							<DurationInput bind:value={it.values.graceSeconds} />
						</Field>
						<Field name="edit.name" label="Name" help="Only changes what it's called here.">
							<Input bind:value={it.values.name} />
						</Field>
					{/if}
					<Switch
						bind:checked={it.values.muted}
						label="Muted"
						help="It keeps being recorded, but never changes a status or opens an incident."
					/>
					{#if !check.configured && !check.managed}
						<p class="text-sm text-ink-2">
							The rules decide about this check now. Once you save, your settings stay whatever the rules say.
						</p>
					{/if}
				</Form>
			</div>
			{#if !check.managed}
				<div class="flex flex-wrap gap-2.5 border-t border-line pt-5">
					{#if check.configured}<Button size="small" onclick={backToRules}>Let the rules decide again</Button>{/if}
					<Button
						size="small"
						href="{resolve('signals/rules')}?{new URLSearchParams({ source: check.sourceId, name: patternFor(check.name) })}"
					>
						Make a rule from it
					</Button>
					{#if source?.kind !== 'builtin'}
						<Button
							size="small"
							blocked={check.incidentId ? "It's part of an open incident" : false}
							onclick={() => void forget()}
						>
							Forget check
						</Button>
					{/if}
				</div>
			{/if}
		{/if}

		<section aria-labelledby="{id}-history" class="border-t-2 border-ink pt-3">
			<h3 id="{id}-history" class="text-xl">What {source?.name ?? 'its source'} said</h3>
			<Loadable from={alerts} rows={3}>
				{#snippet children(list)}
					<ul class="mt-2">
						{#each list as alert (alert.id)}
							<li class="border-t border-line py-2.5">
								<p class="flex flex-wrap items-baseline justify-between gap-x-4">
									<Status group="checkState" value={alert.state} />
									<Time at={alert.occurredAt} as="full" class="text-sm text-ink-2" />
								</p>
								{#if alert.summary}<p class="mt-0.5 break-words">{visible(alert.summary)}</p>{/if}
								{#if alert.payload}
									<details class="mt-1">
										<summary class="text-sm text-ink-2 hover:text-ink">The message it sent</summary>
										<div class="mt-1.5">
											<LogBlock text={alert.payload} label="Message from {source?.name ?? 'the source'}" />
										</div>
									</details>
								{/if}
							</li>
						{:else}
							<li class="py-2.5 text-ink-2">Nothing yet. Each change it reports is listed here.</li>
						{/each}
					</ul>
				{/snippet}
			</Loadable>
		</section>
	</div>
</Sheet>
