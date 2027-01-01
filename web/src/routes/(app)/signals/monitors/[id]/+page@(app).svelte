<script lang="ts">
	import FromPlugin from '#lib/parts/FromPlugin.svelte';
	import BookOpen from '@lucide/svelte/icons/book-open';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Play from '@lucide/svelte/icons/play';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, call } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { effectiveImpact, whyIgnored } from '#lib/config/checks.ts';
	import { milliseconds } from '#lib/config/history.ts';
	import { loadChecks } from '#lib/config/load.ts';
	import { each, kinds, lengthOf, monitorValues, moreKey, problemCount, target, whenItFires } from '#lib/config/monitors.ts';
	import { names, resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Empty, Facts, Loadable, Managed, Menu, Notice, PageHeader, Section, Status, Time } from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';
	import { MonitorActions } from '../actions.svelte.ts';
	import MonitorSheets from '../MonitorSheets.svelte';
	import UseMonitors from '../UseMonitors.svelte';
	import History from './History.svelte';
	import Problems from './Problems.svelte';

	const id = $derived(page.params['id']!);
	const monitors = resource((signal) => call(api.GET('/api/v1/monitors', { signal })), {
		on: ['check.changed', 'settings.changed'],
		every: 2_000,
		maxAge: 15_000
	});
	const checks = loadChecks();
	// The primitive, so a fresh monitor object with the same kind doesn't clear what's loaded.
	const kind = $derived(monitors.data?.find((m) => m.id === id)?.kind);
	// Asked for on an app report only; the header line counts what it named.
	const problems = resource(
		(signal) =>
			kind === 'app'
				? call(api.GET('/api/v1/monitors/{id}/problems', { params: { path: { id } }, signal }))
				: Promise.resolve([]),
		{ on: ['check.changed'], every: 2_000, maxAge: 15_000 }
	);
	// The row that says how much was left out isn't a problem itself, but it means there can be more than are shown.
	const named = $derived.by(() => {
		const current = (problems.data ?? []).filter((p) => p.overSince === null);
		const count = current.filter((p) => p.key !== moreKey).length;
		const left = current.find((p) => p.key === moreKey);
		if (!count) return left ? `none, but ${visible(left.text)}` : 'none';
		return problemCount(count, left?.text ?? '');
	});
	const act = new MonitorActions(
		() => Promise.all([monitors.refresh(), checks.refresh(), problems.refresh()]),
		() => goto(resolve('signals/monitors'))
	);
	const back = { href: resolve('signals/monitors'), label: 'Monitors' };

	let using = $state(false);
	const sentence = (text: string) => (/[.!?]$/.test(text) ? text : `${text}.`);
	const checkPage = (name: string) =>
		`${resolve('signals/checks')}?${new URLSearchParams({ source: 'src_builtin', search: name })}`;
</script>

{#if !monitors.data?.some((m) => m.id === id)}
	<PageHeader title="Monitor" {back} />
{/if}
<Loadable from={monitors} rows={8}>
	{#snippet children(list)}
		{const monitor = $derived(list.find((m) => m.id === id))}
		{#if monitor}
			{const check = $derived(checks.data?.find((c) => c.id === monitor.checkId))}
			{const certificate = $derived(checks.data?.find((c) => c.externalKey === `${monitor.id}:certificate`))}
			{const heartbeat = $derived(monitor.kind === 'heartbeat')}
			{const app = $derived(monitor.kind === 'app')}
			{const waiting = $derived(monitor.enabled && !monitor.lastRunAt)}
			{const chip = $derived(
				waiting
					? 'Waiting'
					: app && check?.state === 'ok'
						? 'Answers'
						: app && check?.state === 'firing'
							? 'No answer'
							: undefined
			)}
			{const firing = $derived(check?.state === 'firing')}
			<!-- Right after its runner's connection broke, the last error is still what the check says. -->
			{const blind = $derived(firing && !!monitor.uncheckedSince && monitor.lastError !== check?.summary)}
			{const heading = $derived(
				blind
					? 'It was down when it was last checked'
					: !heartbeat
						? 'The last check failed'
						: firing
							? 'Why it fires'
							: 'The last run went wrong'
			)}

			{#snippet actions()}
				{#if heartbeat}
					<Button icon={BookOpen} onclick={() => void (act.setup = { id: monitor.id })}>How it reports in</Button>
				{:else}
					<Button icon={Play} needs="responder" blocked={!monitor.enabled && "It's off"} onclick={() => act.runNow(monitor)}>
						Check now
					</Button>
				{/if}
				{#if session.can('admin') && !monitor.managed}
					<Button icon={Pencil} onclick={() => void (act.editing = monitor)}>Edit</Button>
				{/if}
				<Menu label="More for {monitor.name}" items={act.menu(monitor, true)} />
			{/snippet}
			{#snippet what()}
				<span class={['wrap-anywhere', !heartbeat && 'font-mono text-sm']}>{visible(target(monitor))}</span>
			{/snippet}
			{#snippet schedule()}<span class="font-mono text-sm whitespace-nowrap">{monitor.config.schedule}</span>{/snippet}
			{#snippet from()}
				<a href={resolve('responder/runners')} class="link">{names.runner(monitor.runnerId!)}</a>
			{/snippet}
			{#snippet slug()}<span class="font-mono text-sm">{monitor.slug}</span>{/snippet}
			{#snippet hint()}<span class="font-mono text-sm">{monitor.tokenHint}</span>{/snippet}
			{#snippet component()}
				{#if check?.componentId}
					<a href={resolve(`components/${check.componentId}`)} class="link">{names.component(check.componentId)}</a>
				{:else}No component{/if}
			{/snippet}
			{#snippet expiry()}
				{#if certificate}
					<Status
						group="checkState"
						value={certificate.state}
						label={visible(certificate.summary) || undefined}
						class="whitespace-normal!"
					/>
				{/if}
			{/snippet}
			{#snippet added()}<Time at={monitor.createdAt} />{/snippet}

			<PageHeader title={visible(monitor.name)} {back} {actions}>
				<p class="flex flex-wrap items-center gap-x-4 gap-y-2">
					{#if !monitor.enabled}<span class="font-semibold text-ink-2">Off</span>
					{:else if check}
						<Status group="checkState" value={check.state} look="chip" label={chip} />
						{#if !waiting}<span class="text-ink-2"><Time at={check.stateSince} as="lasting" /></span>{/if}
						{#if whyIgnored(check) && !monitor.comparing}
							<span class="text-ink-2">{whyIgnored(check)}, so it opens no incident</span>
						{/if}
					{/if}
				</p>
				<p class="mt-2 max-w-prose text-ink-2">
					{#if !monitor.enabled}Nobody watches this until you turn it on again.
					{:else if heartbeat}
						{#if monitor.lastRunAt}
							The job last reported <Time at={monitor.lastRunAt} />{#if check?.state !== 'firing'}, and {Date.parse(
									monitor.nextRunAt
								) > slowClock.now
									? 'has to'
									: 'should have'} again by <Time at={monitor.nextRunAt} as="full" />{/if}.
						{:else}The job hasn't reported yet. Once it has, Firstline knows when to expect the next one.{/if}
					{:else if !monitor.lastRunAt}{app ? "It hasn't been asked yet." : "It hasn't been checked yet."}
					{:else if app}
						Last asked <Time at={monitor.lastRunAt} />{#if problems.data && !monitor.lastError}, and it named {named}{/if}.
					{:else}
						Last checked <Time at={monitor.lastRunAt} />{monitor.lastLatencyMs !== null && !monitor.lastError
							? `, and it answered in ${milliseconds(monitor.lastLatencyMs)}`
							: ''}.
					{/if}
				</p>
			</PageHeader>

			<div class="mb-9 space-y-3 empty:hidden">
				<FromPlugin from={monitor} monitor />
				{#if monitor.managed}<Managed look="notice" />{/if}
				{#if monitor.enabled && monitor.lastError}
					<Notice
						tone={firing ? 'bad' : monitor.cutOffAt ? 'work' : 'warn'}
						title={firing || (check?.state === 'ok' && !monitor.cutOffAt) ? heading : undefined}
					>
						<span class="wrap-anywhere">
							{#if blind && check?.summary}{sentence(visible(check.summary))}{/if}
							{sentence(visible(monitor.lastError))}
						</span>
						{#if check?.state === 'ok' && !monitor.cutOffAt}
							<span class="text-ink-2">
								That was {monitor.failures === 1 ? 'once' : `${monitor.failures} times in a row`}, and it fires at {monitor.failuresToFire}.
							</span>
						{/if}
					</Notice>
				{/if}
				{#if monitor.comparing}
					<Notice title="It still runs beside the tool it came from">
						Until you use it, it opens no incident and isn't on the status page.
						{#snippet actions()}
							{#if session.can('admin')}<Button size="small" onclick={() => void (using = true)}>Use it</Button>{/if}
							<Button size="small" href={resolve('signals/monitors/comparing')}>Compare</Button>
						{/snippet}
					</Notice>
				{/if}
			</div>

			<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_21rem]">
				<div class="min-w-0 space-y-10">
					{#if app}
						{#key monitor.id}<Problems {monitor} {problems} checks={checks.data} onchange={act.reload} />{/key}
					{/if}
					{#key monitor.id}<History {monitor} />{/key}
				</div>
				<div class="min-w-0 space-y-10">
					<Section title="What it does">
						<p class="mb-4">{whenItFires(monitorValues(monitor))}</p>
						<Facts
							facts={[
								{ label: 'Kind', value: kinds.find((k) => k.value === monitor.kind)!.label },
								monitor.config.schedule
									? { label: 'Schedule', value: schedule }
									: { label: heartbeat ? 'Expects' : app ? 'Request' : 'Checks', value: what },
								!!monitor.config.schedule && { label: 'Time zone', value: monitor.config.timezone || 'UTC' },
								!!monitor.config.resolver && { label: 'Asks', value: visible(monitor.config.resolver) },
								!heartbeat && { label: 'How often', value: `Every ${each(monitor.intervalSeconds)}` },
								heartbeat &&
									!!monitor.config.heartbeatGraceSeconds && {
										label: 'May be late',
										value: lengthOf(monitor.config.heartbeatGraceSeconds)
									},
								!heartbeat && !app && { label: 'From', value: monitor.runnerId ? from : 'Firstline itself' },
								!!certificate && { label: 'Certificate', value: expiry },
								heartbeat && !!monitor.tokenHint && { label: 'Address', value: hint },
								!!monitor.slug && { label: 'Slug', value: slug },
								{ label: 'Belongs to', value: component },
								!!check?.componentId && { label: 'When it fires', value: word('impact', effectiveImpact(check)).label },
								{ label: 'Added', value: added }
							]}
						/>
						<Button size="small" class="mt-4" href={checkPage(monitor.name)}>
							{session.can('admin') ? 'Change what it counts as' : 'See its check'}
						</Button>
					</Section>
				</div>
			</div>
			{#if using}<UseMonitors bind:open={using} monitors={[monitor]} ondone={act.reload} />{/if}
		{:else}
			<Empty title="This monitor is gone">Somebody deleted it, or the address is wrong.</Empty>
		{/if}
		<MonitorSheets actions={act} monitors={list} />
	{/snippet}
</Loadable>
