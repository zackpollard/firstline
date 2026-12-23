<!-- Adds or edits a monitor. Each kind shows only its own fields. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import { api, call, type CheckSettings, type CreatedMonitor, type Monitor } from '#lib/api/index.ts';
	import {
		kinds,
		monitorBody,
		monitorValues,
		recordTypes,
		securely,
		usualFailures,
		usualInterval,
		whenItFires
	} from '#lib/config/monitors.ts';
	import { shared } from '#lib/data/index.ts';
	import {
		Button,
		Checkbox,
		Choice,
		DurationInput,
		Field,
		Form,
		form,
		Input,
		localTimezone,
		PairsInput,
		Picker,
		Select,
		TagInput,
		TimezoneSelect,
		toast
	} from '#lib/ui/index.ts';

	interface Props {
		monitor?: Monitor | undefined;
		ondone: (created?: CreatedMonitor) => void;
		oncancel: () => void;
	}
	let { monitor, ondone, oncancel }: Props = $props();

	let created: CreatedMonitor | undefined;
	const start = untrack(() => ({
		...monitorValues(monitor),
		componentId: null as string | null,
		impact: 'outage' as 'outage' | 'degraded' | 'none'
	}));
	// Most people mean their own clock. One that's there already and says nothing goes by UTC.
	if (!start.config.schedule) start.config.timezone = localTimezone;
	const it = form(start, async ({ componentId, impact, ...values }) => {
		// Without a component the rules get to place it, and any setting at all would keep them away.
		const check: CheckSettings = componentId ? { componentId, impact } : {};
		if (monitor)
			await call(api.PUT('/api/v1/monitors/{id}', { params: { path: { id: monitor.id } }, body: monitorBody(values) }));
		else created = await call(api.POST('/api/v1/monitors', { body: monitorBody(values, check) }));
		toast.ok(monitor ? `${values.name} saved.` : `${values.name} added.`);
	});
	const values = $derived(it.values);

	let ownInterval = $state(untrack(() => !!monitor));
	/** The runners that could check it, and the one that does, also when it's gone. */
	const places = $derived([
		{ value: '', label: 'Firstline itself' },
		...(shared.runners.data ?? [])
			.filter((r) => !r.revokedAt || r.id === start.runnerId)
			.map((r) => ({ value: r.id, label: r.revokedAt ? `${r.name}, which was cut off` : r.name })),
		...(start.runnerId && shared.runners.data && !shared.runners.data.some((r) => r.id === start.runnerId)
			? [{ value: start.runnerId, label: 'A runner that was removed' }]
			: [])
	]);

	const tricky = [
		'slug',
		'timeoutSeconds',
		'config.certWarnDays',
		'config.certDaysLeft',
		'config.method',
		'config.headers',
		'config.expectStatus',
		'config.expectBody',
		'config.resolver',
		'config.expectRecord'
	];
	/** A runner has to be told which DNS server to ask, so that isn't among the options then. */
	const needsResolver = $derived(it.values.kind === 'dns' && !!it.values.runnerId);
	const { config } = start;
	let more = $state(
		!!(config.expectBody || config.expectStatus.length || Object.keys(config.headers).length || config.method !== 'GET') ||
			!!(config.noRedirects || config.skipTlsVerify || config.resolver || config.expectRecord || config.ignoreUnfinished) ||
			!!(start.slug || config.certDaysLeft || config.certWarnDays !== null)
	);
	// An error must not hide behind a closed fold.
	$effect(() => {
		if (tricky.some((field) => it.errors[field] && !(needsResolver && field === 'config.resolver'))) more = true;
	});
</script>

{#snippet resolver()}
	<Field
		name="config.resolver"
		label="Ask this DNS server"
		optional={!needsResolver}
		help={needsResolver ? undefined : "Empty uses the one that Firstline's host uses."}
	>
		<Input mono bind:value={it.values.config.resolver} placeholder="192.168.1.1" />
	</Field>
{/snippet}

<Form of={it} submit={monitor ? 'Save changes' : 'Add monitor'} ondone={() => ondone(created)} {oncancel}>
	{#if !monitor}
		<Field name="kind" label="What should it check?" group>
			<Choice
				bind:value={it.values.kind}
				options={kinds}
				onchange={(kind) => {
					if (!ownInterval) it.values.intervalSeconds = usualInterval(kind);
				}}
			/>
		</Field>
	{/if}
	<Field name="name" label="Name" help={values.kind === 'heartbeat' ? 'The job it waits for.' : undefined}>
		<Input bind:value={it.values.name} />
	</Field>

	{#if values.kind === 'http'}
		<Field name="config.url" label="Address">
			<Input type="url" mono bind:value={it.values.config.url} placeholder="https://" />
		</Field>
	{:else if values.kind === 'tcp'}
		<Field name="config.address" label="Host and port" help="Such as 192.168.1.10:5432 or nas.lan:22.">
			<Input mono bind:value={it.values.config.address} />
		</Field>
	{:else if values.kind === 'dns'}
		<div class="grid grid-cols-[minmax(0,1fr)_7rem] gap-3">
			<Field name="config.hostname" label="Name to look up"><Input mono bind:value={it.values.config.hostname} /></Field>
			<Field name="config.recordType" label="Record">
				<Select bind:value={it.values.config.recordType} options={recordTypes} />
			</Field>
		</div>
	{:else if values.kind === 'ping'}
		<Field name="config.hostname" label="Name or address"><Input mono bind:value={it.values.config.hostname} /></Field>
	{/if}

	{#if values.kind !== 'heartbeat' && places.length > 1}
		<Field
			name="runnerId"
			label="Check it from"
			{...values.runnerId && {
				help: `The runner's own file has to allow it, with monitors: true and the ${needsResolver ? 'DNS server' : 'address'} in its network list.`
			}}
		>
			<Select bind:value={it.values.runnerId} options={places} />
		</Field>
		{#if needsResolver}{@render resolver()}{/if}
	{/if}

	{#if values.kind === 'heartbeat'}
		<Field name="when" label="When does it report?" group>
			<Choice
				bind:value={it.values.when}
				options={[
					{ value: 'every', label: 'Every so often', help: 'At least once in a certain time, whenever that is.' },
					{ value: 'schedule', label: 'At set times', help: 'On a cron schedule, such as every night at 03:00.' }
				]}
			/>
		</Field>
	{/if}
	{#if values.kind === 'heartbeat' && values.when === 'schedule'}
		<div class="grid grid-cols-1 gap-x-3 gap-y-5 sm:grid-cols-2">
			<Field name="config.schedule" label="Cron schedule">
				<Input mono bind:value={it.values.config.schedule} placeholder="0 3 * * *" />
			</Field>
			<Field name="config.timezone" label="Time zone">
				<TimezoneSelect bind:value={() => it.values.config.timezone || 'UTC', (zone) => (it.values.config.timezone = zone)} />
			</Field>
			<p class="-mt-3 text-sm text-ink-2 sm:col-span-2">
				Minute, hour, day of the month, month and day of the week, as in a crontab. Words such as @daily work too.
			</p>
		</div>
	{:else}
		<Field name="intervalSeconds" label={values.kind === 'heartbeat' ? 'It should report every' : 'Look every'}>
			<DurationInput
				in={[1, 60, 3600, 86_400]}
				bind:value={
					() => it.values.intervalSeconds,
					(next) => {
						if (next !== it.values.intervalSeconds) ownInterval = true;
						it.values.intervalSeconds = next ?? null;
					}
				}
			/>
		</Field>
	{/if}
	{#if values.kind === 'heartbeat'}
		<Field
			name="config.heartbeatGraceSeconds"
			label="And may be late by"
			help={`Leave room for a run that takes longer than usual.${values.config.ignoreUnfinished ? '' : ' A job that says when it starts has this long to finish.'}`}
		>
			<DurationInput in={[60, 3600, 86_400]} bind:value={it.values.config.heartbeatGraceSeconds} />
		</Field>
	{/if}
	<!-- A heartbeat only has this when someone already asked for more than one. -->
	{#if values.kind !== 'heartbeat' || (monitor && monitor.failuresToFire > 1)}
		<Field name="failuresToFire" label="Failures before it fires" help="In a row. More than one ignores a single lost packet.">
			<Input
				type="number"
				min="1"
				max="20"
				inputmode="numeric"
				class="w-28!"
				placeholder={String(usualFailures(values.kind))}
				bind:value={it.values.failuresToFire}
			/>
		</Field>
	{/if}
	<p class="border-l-4 border-line-strong bg-surface px-4 py-3" role="status">{whenItFires(values)}</p>

	<details bind:open={more} class="border-y border-line">
		<summary class="py-3 font-semibold">More options</summary>
		<div class="flex flex-col gap-5 pb-5">
			{#if values.kind === 'heartbeat'}
				<Field name="slug" label="Slug" optional help="With one, the job can also report with the ping key, at /ping/key/slug.">
					<Input mono bind:value={it.values.slug} placeholder="nightly-backup" />
				</Field>
				<!-- Only older heartbeats have a say in this, and whoever switches it on can switch it off again. -->
				{#if start.config.ignoreUnfinished !== null}
					<Checkbox
						bind:checked={() => !it.values.config.ignoreUnfinished, (on) => (it.values.config.ignoreUnfinished = !on)}
						label="Fire when a run starts and doesn't finish in time"
						help={start.config.ignoreUnfinished
							? "It's off because this heartbeat is older than that. Before you switch it on, check that the time it may be late by is enough for a whole run."
							: 'Without it, a run that never finishes only shows when the next report is missed.'}
					/>
				{/if}
			{:else}
				<Field name="timeoutSeconds" label="Give up after" help="In seconds, 60 at most.">
					<Input type="number" min="1" max="60" inputmode="numeric" class="w-28!" bind:value={it.values.timeoutSeconds} />
				</Field>
			{/if}
			{#if values.kind === 'http'}
				{#if values.config.certDaysLeft}
					<Field
						name="config.certDaysLeft"
						label="Goes down when its certificate has fewer days left than"
						help="With a check of its own, a certificate that's about to expire doesn't look like an outage."
					>
						<div class="flex flex-wrap gap-2.5">
							<Input type="number" min="1" inputmode="numeric" class="w-28!" bind:value={it.values.config.certDaysLeft} />
							<Button onclick={() => void (it.values.config.certDaysLeft = null)}>Give it a check of its own</Button>
						</div>
					</Field>
				{:else if securely(values.config)}
					<Field
						name="config.certWarnDays"
						label="Warn before its certificate expires"
						optional
						help="In days, 0 for never. The certificate has a check of its own that only you see. Empty means 14, or a quarter of the time it's valid if that's shorter."
					>
						<Input
							type="number"
							min="0"
							max="365"
							inputmode="numeric"
							class="w-28!"
							placeholder="14"
							bind:value={it.values.config.certWarnDays}
						/>
					</Field>
				{/if}
				<Field
					name="config.expectStatus"
					label="Answers that are fine"
					optional
					help="Status codes or ranges, such as 200-299 or 401. Empty means any from 200 to 299."
				>
					<TagInput bind:value={it.values.config.expectStatus} />
				</Field>
				<Field name="config.expectBody" label="Text the page has to contain" optional>
					<Input bind:value={it.values.config.expectBody} />
				</Field>
				<Field name="config.method" label="Method">
					<Select
						bind:value={it.values.config.method}
						options={['GET', 'HEAD', 'POST', 'OPTIONS'].map((value) => ({ value, label: value }))}
					/>
				</Field>
				<Field
					name="config.headers"
					label="Headers"
					group
					optional
					help={'Write {{secret.name}} for a password or token, and store it under Settings, Secrets.'}
				>
					<PairsInput bind:value={it.values.config.headers} names={['Header', 'Value']} />
				</Field>
				<Checkbox bind:checked={it.values.config.noRedirects} label="Don't follow redirects" />
				<Checkbox
					bind:checked={it.values.config.skipTlsVerify}
					label="Accept any certificate"
					help="For devices with a certificate they made themselves. Someone in between could then answer instead."
				/>
			{:else if values.kind === 'dns'}
				<Field name="config.expectRecord" label="Expected answer" optional help="Empty accepts any answer.">
					<Input mono bind:value={it.values.config.expectRecord} />
				</Field>
				{#if !needsResolver}{@render resolver()}{/if}
			{/if}
		</div>
	</details>

	{#if monitor}
		<p class="text-sm text-ink-2">
			What it belongs to and how it counts is set on
			<a href="{resolve('signals/checks')}?{new URLSearchParams({ source: 'src_builtin', search: monitor.name })}" class="link">
				its check
			</a>.
		</p>
	{:else}
		<Field name="check.componentId" label="Belongs to" optional help="Without one, the rules decide.">
			<Picker
				bind:value={it.values.componentId}
				options={(shared.components.data ?? []).map((c) => ({ value: c.id, label: c.name, help: c.description }))}
			/>
		</Field>
		{#if values.componentId}
			<Field name="check.impact" label="When it fires">
				<Select
					bind:value={it.values.impact}
					options={[
						{ value: 'outage', label: "It's an outage" },
						{ value: 'degraded', label: "It's degraded" },
						{ value: 'none', label: 'It has no impact' }
					]}
				/>
			</Field>
		{/if}
	{/if}
</Form>
