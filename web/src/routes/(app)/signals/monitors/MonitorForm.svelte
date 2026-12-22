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
		usualFailures,
		usualInterval,
		whenItFires
	} from '#lib/config/monitors.ts';
	import { shared } from '#lib/data/index.ts';
	import {
		Checkbox,
		Choice,
		DurationInput,
		Field,
		Form,
		form,
		Input,
		PairsInput,
		Picker,
		Select,
		TagInput,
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
	const tricky = [
		'config.method',
		'config.headers',
		'config.expectStatus',
		'config.expectBody',
		'config.resolver',
		'config.expectRecord'
	];
	const { config } = start;
	let more = $state(
		!!(config.expectBody || config.expectStatus.length || Object.keys(config.headers).length || config.method !== 'GET') ||
			!!(config.noRedirects || config.skipTlsVerify || config.resolver || config.expectRecord)
	);
	// An error must not hide behind a closed fold.
	$effect(() => {
		if (tricky.some((field) => it.errors[field])) more = true;
	});
</script>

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
		<Field
			name="config.certDaysLeft"
			label="Warn before its certificate expires"
			optional
			help="In days. The monitor itself fires when fewer are left. Empty gives the certificate a check of its own."
		>
			<Input type="number" min="1" inputmode="numeric" class="w-28!" bind:value={it.values.config.certDaysLeft} />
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

	{#if values.config.schedule}
		<p>It should report on the schedule <code>{values.config.schedule}</code>, {values.config.timezone || 'UTC'}.</p>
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
			help="Leave room for a run that takes longer than usual."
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

	{#if values.kind !== 'heartbeat'}
		<details bind:open={more} class="border-y border-line">
			<summary class="py-3 font-semibold">More options</summary>
			<div class="flex flex-col gap-5 pb-5">
				<Field name="timeoutSeconds" label="Give up after" help="In seconds, 60 at most.">
					<Input type="number" min="1" max="60" inputmode="numeric" class="w-28!" bind:value={it.values.timeoutSeconds} />
				</Field>
				{#if values.kind === 'http'}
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
					<Field
						name="config.resolver"
						label="Ask this DNS server"
						optional
						help="Empty uses the one that Firstline's host uses."
					>
						<Input mono bind:value={it.values.config.resolver} placeholder="192.168.1.1" />
					</Field>
				{/if}
			</div>
		</details>
	{/if}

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
