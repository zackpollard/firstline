<!-- Adds or edits a monitor. Each kind shows only its own fields. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import {
		api,
		call,
		type CheckSettings,
		type CreatedMonitor,
		type Monitor,
		type Request as NamedRequest,
		type TryMonitorAnswer
	} from '#lib/api/index.ts';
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
	import { resource, shared } from '#lib/data/index.ts';
	import { plural, visible } from '#lib/format.ts';
	import {
		Button,
		Checkbox,
		Choice,
		DurationInput,
		Field,
		Form,
		focusFirstWrong,
		form,
		Input,
		invalid,
		localTimezone,
		Notice,
		PairsInput,
		Picker,
		Select,
		TagInput,
		Textarea,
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
	/** How many saves have started. A try sent before one ignores its answer, whenever it comes. */
	let saves = 0;
	/** Names on two rows under "Only these entries" and under "Except these entries": the last row would win
	 *  silently, so they're refused. */
	const twice = $state<Record<'only' | 'except', string[]>>({ only: [], except: [] });
	/** Whether a row there has values and no field. */
	const nameless = $state({ only: false, except: false });
	/** Refuses the rows that wouldn't be sent as they look, at the field: the server can't see them, and
	 *  more entries would count than the form says. What was saved like that already stays. */
	function refuseRows() {
		for (const filter of ['only', 'except'] as const) {
			const wrong = (why: string) => invalid(`config.read.${filter}`, why);
			if (twice[filter].length) throw wrong(`${twice[filter][0]} is there twice. Put its values in one row, with commas.`);
			if (nameless[filter]) throw wrong('One row has values and no field. Name the field, or remove the row.');
			for (const [field, text] of Object.entries(it.values.config.read[filter]))
				if (!text.replaceAll(',', '').trim() && text !== start.config.read[filter][field])
					throw wrong(
						`${field} has no values. Say which ones ${filter === 'only' ? 'count' : "don't count"}, or remove the row.`
					);
		}
	}
	const it = form(start, async ({ componentId, impact, ...values }) => {
		saves++;
		if (values.kind === 'app') refuseRows();
		// Without a component the rules get to place it, and any setting at all would keep them away.
		const check: CheckSettings = componentId ? { componentId, impact } : {};
		if (monitor)
			await call(
				api.PUT('/api/v1/monitors/{id}', { params: { path: { id: monitor.id } }, body: monitorBody(values, undefined, monitor) })
			);
		else created = await call(api.POST('/api/v1/monitors', { body: monitorBody(values, check) }));
		toast.ok(monitor ? `${values.name} saved.` : `${values.name} added.`);
	});
	const values = $derived(it.values);
	const app = $derived(values.kind === 'app');

	let ownInterval = $state(untrack(() => !!monitor));
	/** Whether somebody chose the impact themselves, so changing the kind doesn't overwrite it. */
	let impactPicked = $state(false);
	/** The requests, loaded only while an app report is being made; it says where one is sent from. */
	const catalog = resource(
		(signal) => (values.kind === 'app' ? call(api.GET('/api/v1/requests', { signal })) : Promise.resolve(undefined)),
		{ on: ['settings.changed'] }
	);
	/** A request a monitor can use reads or operates, and takes no arguments. */
	const usable = (r: NamedRequest) => (r.class === 'read' || r.class === 'operate') && !Object.keys(r.args ?? {}).length;
	const requests = $derived(catalog.data?.requests);
	const requestOptions = $derived.by(() => {
		const list = (requests ?? [])
			.filter(usable)
			.map((r) => ({ value: r.name, label: r.class === 'operate' ? `${r.name} (operate)` : r.name }));
		const chosen = it.values.config.request;
		// A request that's saved and no longer usable stays, so the setting isn't lost silently.
		if (chosen && !list.some((o) => o.value === chosen))
			list.push({ value: chosen, label: requests ? `${chosen}, which it can't use any more` : chosen });
		return [{ value: '', label: 'Choose a request' }, ...list];
	});
	/** Whether the chosen request can do something to the app. */
	const operates = $derived(!!requests?.some((r) => r.name === it.values.config.request && r.class === 'operate'));
	/** With no request a monitor can use, the field is replaced by where requests are kept. */
	const noRequests = $derived(!!requests && !requests.some(usable) && !it.values.config.request);

	/** What trying it gave, and the form as it was then. The result shows only while the form is still
	 *  what was tried: leaving a field with Tab, without typing, changes nothing. */
	let tried = $state.raw<{ json: string; answer: TryMonitorAnswer }>();
	const triedAnswer = $derived(tried && JSON.stringify(it.values) === tried.json ? tried.answer : undefined);
	async function tryIt(event: MouseEvent) {
		const form = (event.currentTarget as HTMLElement | null)?.closest('form') ?? undefined;
		const sent = $state.snapshot(it.values);
		const json = JSON.stringify(sent);
		const save = saves;
		it.errors = {};
		it.message = undefined;
		try {
			refuseRows();
			const answer = await call(api.POST('/api/v1/monitors/try', { body: monitorBody(it.values, undefined, monitor) }));
			// A late answer changes nothing: not when the form moved on, and not when a save started since.
			if (JSON.stringify(it.values) === json && saves === save) tried = { json, answer };
		} catch (error) {
			if (JSON.stringify(it.values) !== json || saves !== save) return;
			tried = undefined;
			it.answered(sent, error);
			// As a refused save does: the focus goes to the first field that's wrong.
			await focusFirstWrong(form);
		}
	}
	const sentence = (text: string) => (/[.!?]$/.test(text) ? text : `${text}.`);
	const report = $derived(triedAnswer?.report ?? undefined);
	/** Why a try gave nothing to read: nobody could ask, or there was no answer to read. */
	const refused = $derived(triedAnswer?.notAsked ?? triedAnswer?.problem);
	const total = $derived(report ? report.problems.length + report.leftOut : 0);
	const shown = $derived(report?.problems.slice(0, 10) ?? []);
	/** The sentence that says what trying it found. */
	function triedSentence(found: NonNullable<TryMonitorAnswer['report']>): string {
		const problems = found.problems.length + found.leftOut;
		if (!found.entries) return 'The list is empty, so nothing is wrong.';
		const looked = plural(found.entries, 'entry', 'entries');
		if (!problems) return `It looked at ${looked} and none is a problem.`;
		return `It looked at ${looked} and ${problems === 1 ? '1 is a problem' : `${problems} are problems`}.`;
	}
	/** What a try didn't look at, when the list was longer than the entries it reads. */
	function unreadSentence(found: NonNullable<TryMonitorAnswer['report']>): string {
		const more = plural(found.unread, 'more entry', 'more entries');
		return `${more} ${found.unread === 1 ? "wasn't" : "weren't"} looked at. It reads the first ${found.entries}.`;
	}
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

	const tricky = $derived([
		'slug',
		'timeoutSeconds',
		'config.certWarnDays',
		'config.certDaysLeft',
		'config.method',
		'config.headers',
		'config.expectStatus',
		'config.expectBody',
		'config.resolver',
		'config.expectRecord',
		// An app report keeps its own fields behind the fold too.
		...(app ? ['config.read.except', 'config.read.id', 'config.read.link', 'failuresToFire'] : [])
	]);
	/** A runner has to be told which DNS server to ask, so that isn't among the options then. */
	const needsResolver = $derived(it.values.kind === 'dns' && !!it.values.runnerId);
	const { config } = start;
	let more = $state(
		!!(config.expectBody || config.expectStatus.length || Object.keys(config.headers).length || config.method !== 'GET') ||
			!!(config.noRedirects || config.skipTlsVerify || config.resolver || config.expectRecord || config.ignoreUnfinished) ||
			!!(start.slug || config.certDaysLeft || config.certWarnDays !== null) ||
			!!(start.kind === 'app' && (Object.keys(config.read.except).length || config.read.id.length || config.read.link))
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

{#snippet failures()}
	<Field
		name="failuresToFire"
		label="Failures before it fires"
		help={app
			? "How many times in a row the app may fail to answer. Its problems don't wait for this."
			: 'In a row. More than one ignores a single lost packet.'}
	>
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
{/snippet}

{#snippet timeout()}
	<Field name="timeoutSeconds" label="Give up after" help={app ? 'In seconds, 300 at most.' : 'In seconds, 60 at most.'}>
		<Input type="number" min="1" max={app ? 300 : 60} inputmode="numeric" class="w-28!" bind:value={it.values.timeoutSeconds} />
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
					// An app report counts as degraded and the others as an outage, unless somebody picked.
					if (!impactPicked) it.values.impact = kind === 'app' ? 'degraded' : 'outage';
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

	{#if app}
		{#if noRequests}
			<Notice>
				An app report sends a request that's saved
				<a href={resolve('responder/tools')} target="_blank" rel="noopener noreferrer" class="link">here</a>, and there is none it
				can use yet.
			</Notice>
		{:else}
			<Field
				name="config.request"
				label="Request to send"
				help={catalog.error
					? `The requests couldn't be loaded. ${catalog.error.message}`
					: operates
						? 'This one can change the app. Once the monitor is saved, it goes out every time without asking anybody.'
						: undefined}
			>
				<Select bind:value={it.values.config.request} options={requestOptions} />
			</Field>
		{/if}
		<Field
			name="config.read.list"
			label="Where the list is"
			optional
			help="Empty if the answer itself is the list. For a list further inside, its path, such as data.issues. If it's a table, @name stands for the name of a row."
		>
			<Input mono bind:value={it.values.config.read.list} />
		</Field>
		<Field name="config.read.text" label="Text to show" help="The fields that say what's wrong, such as message.">
			<TagInput bind:value={it.values.config.read.text} />
		</Field>
		<Field
			name="config.read.only"
			label="Only these entries"
			group
			optional
			help="Empty counts every entry as a problem. The value @any means that the field is there, whatever it says."
		>
			<PairsInput
				bind:value={it.values.config.read.only}
				bind:twice={twice.only}
				bind:nameless={nameless.only}
				names={['Field', 'Values']}
			/>
		</Field>
		<div>
			<Button onclick={tryIt}>Try it</Button>
			<p class="mt-1.5 max-w-prose text-sm text-ink-2">
				Sends the request once and saves nothing. To see what the app answers, set <strong>What comes back</strong> to
				<strong>Up to 4 KiB of text</strong> in the request and try it under
				<a href={resolve('responder/tools')} target="_blank" rel="noopener noreferrer" class="link">Responder, Tools</a>.
			</p>
			<!-- There before the result is, so a screen reader announces what fills it. -->
			<div role="status" class="mt-3 text-sm empty:hidden">
				{#if triedAnswer}
					{#if refused}
						<p class="wrap-anywhere">It didn't work: {sentence(visible(refused))}</p>
					{:else if report}
						<p>{triedSentence(report)}</p>
						{#if report.unread > 0}
							<p class="mt-1 text-ink-2">{unreadSentence(report)}</p>
						{/if}
						{#if total > 0}
							<ul class="mt-1 list-disc pl-5">
								{#each shown as problem, i (i)}
									<li class="wrap-anywhere">{visible(problem.text)}</li>
								{/each}
							</ul>
							{#if total > shown.length}
								<p class="mt-1 text-ink-2">and {total - shown.length} more</p>
							{/if}
						{/if}
					{/if}
				{/if}
			</div>
		</div>
	{/if}

	{#if values.kind !== 'heartbeat' && !app && places.length > 1}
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
		<Field
			name="intervalSeconds"
			label={values.kind === 'heartbeat' ? 'It should report every' : 'Look every'}
			help={app ? 'At least 5 minutes, at most 31 days.' : undefined}
		>
			<DurationInput
				in={app ? [60, 3600, 86_400] : [1, 60, 3600, 86_400]}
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
	<!-- A heartbeat only has this when someone already asked for more than one. An app report keeps it under More options. -->
	{#if !app && (values.kind !== 'heartbeat' || (monitor && monitor.failuresToFire > 1))}
		{@render failures()}
	{/if}
	<p class="border-l-4 border-line-strong bg-surface px-4 py-3" role="status">{whenItFires(values)}</p>
	{#if app}
		<Field
			name="config.help"
			label="What to do about it"
			optional
			help="It goes along with every problem, to people and to the responder."
		>
			<Textarea bind:value={it.values.config.help} maxlength={2000} rows={4} />
		</Field>
	{/if}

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
			{:else if !app}
				{@render timeout()}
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
			{:else if app}
				<Field
					name="config.read.except"
					label="Except these entries"
					group
					optional
					help="An entry doesn't count if one of these fields has one of its values, or anything at all with @any."
				>
					<PairsInput
						bind:value={it.values.config.read.except}
						bind:twice={twice.except}
						bind:nameless={nameless.except}
						names={['Field', 'Values']}
					/>
				</Field>
				<Field
					name="config.read.id"
					label="What makes it the same problem"
					optional
					help="Empty goes by the text. Name a field if the text changes while the problem stays the same, such as a number of minutes."
				>
					<TagInput bind:value={it.values.config.read.id} />
				</Field>
				<Field name="config.read.link" label="Link" optional help="A field with an address to read more.">
					<Input mono bind:value={it.values.config.read.link} />
				</Field>
				<Field
					name="config.expectStatus"
					label="Answers that can be read"
					optional
					help="Some apps answer 400 together with the list. Empty means 200 to 299."
				>
					<TagInput bind:value={it.values.config.expectStatus} />
				</Field>
				{@render failures()}
				{@render timeout()}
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
					bind:value={
						() => it.values.impact,
						(impact) => {
							impactPicked = true;
							it.values.impact = impact;
						}
					}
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
