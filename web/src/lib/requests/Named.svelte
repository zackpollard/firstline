<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import {
		api,
		call,
		versioned,
		ifMatch,
		type Catalog,
		type StoreKey,
		type Request as NamedRequest,
		type RequestSecret,
		type SecretStore,
		type Versioned
	} from '#lib/api/index.ts';
	import { byline, isCurrent, missing, nameOf, providerOf } from '#lib/config/catalog.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { dotted } from '#lib/format.ts';
	import FromPlugin from '#lib/parts/FromPlugin.svelte';
	import { Button, Dialog, Section, Loadable, confirm, toast } from '#lib/ui/index.ts';
	import Glyph from '#lib/ui/Glyph.svelte';
	import RequestForm from './RequestForm.svelte';
	import StoreForm from './StoreForm.svelte';
	import { secretsOf } from './template.ts';
	import Trial from './Trial.svelte';
	let { secrets = false, stored = [] }: { secrets?: boolean; stored?: string[] } = $props();
	const data = resource((signal) => versioned(api.GET('/api/v1/requests', { signal })), { on: ['settings.changed'] });
	const plugins = resource((signal) => call(api.GET('/api/v1/plugins', { signal })), { on: ['settings.changed'] });
	const pluginOf = (request: string) => {
		const from = plugins.data?.find((p) => p.requests.includes(request));
		return from ? { plugin: from.id, paused: !from.enabled } : {};
	};
	type Kind = 'secrets' | 'secretStores' | 'requests';
	let kind = $state<Kind>('requests');
	let base = $state.raw<Versioned<Catalog>>();
	let index = $state(-1);
	let secret = $state<RequestSecret>({ name: '' });
	let runners = $state('');
	let hosts = $state('');
	let open = $state(false);
	/** Goes up when a dialog opens or closes, so that something slow can tell whether anyone still waits for it. */
	let turn = 0;
	let tested = $state.raw<{ name: string; keys: StoreKey[] }>();
	let testing = $state(false);
	let trial = $state.raw<{ row: NamedRequest; revision: string }>();
	let trying = $state(false);
	/** The request that a link leads to. The page isn't that long yet when the browser looks for it. */
	let sought = location.hash.replace(/^#request-/, '');
	const arrive = (name: string) => (row: HTMLElement) => {
		if (name !== sought) return;
		sought = ''; // Only once, because the list loads again by itself.
		row.scrollIntoView({ block: 'start' });
	};
	const labels = { secrets: 'Secret access', secretStores: 'Secret store', requests: 'Request' };
	function edit(k: Kind, i = -1) {
		turn += 1;
		base = data.data!;
		kind = k;
		index = i;
		secret = { ...(base.list.secrets[i] ?? { name: '' }) };
		runners = secret.runners?.join(', ') ?? '';
		hosts = secret.hosts?.join(', ') ?? '';
		open = true;
	}
	async function save(current: Versioned<Catalog>, k: Kind, i: number, value?: RequestSecret | SecretStore | NamedRequest) {
		const began = turn;
		const rows = [...current.list[k]];
		if (value) rows.splice(i < 0 ? rows.length : i, i < 0 ? 0 : 1, value);
		else rows.splice(i, 1);
		await call(
			api.PUT('/api/v1/requests', { params: { header: ifMatch(current.version) }, body: { ...current.list, [k]: rows } })
		);
		if (turn === began) open = false;
		toast.ok(value ? 'Settings saved.' : 'Removed.');
		await data.refresh();
	}
	function remove(k: Kind, i: number) {
		const current = data.data!;
		return confirm({
			title: 'Remove ' + current.list[k][i]!.name + '?',
			body: 'This removes its request settings. Stored secret values stay in Firstline.',
			action: 'Remove',
			danger: true,
			run: () => save(current, k, i)
		});
	}
	async function test(name: string) {
		const began = (turn += 1);
		const keys = await call(api.POST('/api/v1/secret-stores/{name}/test', { params: { path: { name } } }));
		if (turn !== began) return;
		tested = { name, keys };
		testing = true;
	}
	/** What tells a store apart, in the order its kind asks for it. */
	function details(s: SecretStore) {
		const provider = providerOf('stores', s.kind);
		return dotted([nameOf('stores', s.kind), byline(provider), ...(provider?.fields.map((f) => s.config[f.name]) ?? [])]);
	}
	/** What the store that a secret is in calls a key. */
	const keyIn = (stores: readonly SecretStore[], name: string | undefined) =>
		providerOf('stores', stores.find((s) => s.name === name)?.kind ?? '')?.display.key;
</script>

{#snippet controls(k: Kind, i: number, managed: boolean, gone?: string)}
	{#if managed}<span class="text-sm text-ink-2">Managed in files</span>{:else}
		<Button size="small" blocked={gone} onclick={() => edit(k, i)}>Edit</Button>
		<Button size="small" look="quiet" onclick={() => remove(k, i)}>Remove</Button>
	{/if}
{/snippet}
<Loadable from={data}>
	{#snippet children(current)}
		{const list = $derived(current.list)}
		{#if secrets}
			<Section
				title="Secret stores"
				help="Where you keep secrets already. Firstline reads one when a request or a script needs it."
			>
				{#snippet actions()}<Button icon={Plus} onclick={() => edit('secretStores')}>Connect a store</Button>{/snippet}
				{#each list.secretStores as s, i}
					{const gone = $derived(missing('stores', s.kind))}
					{const loading = $derived(
						providerOf('stores', s.kind) && isCurrent(providerOf('stores', s.kind)!, list.installed)
							? undefined
							: shared.integrations.error
								? "What it asks for couldn't be loaded. Reload the page to try again"
								: 'Still loading what it asks for'
					)}
					<div class="row">
						<div class="min-w-0 grow basis-64 break-words">
							<strong>{s.name}</strong>
							<p>{details(s)}</p>
							<p class="text-sm text-ink-2">
								{s.askForKeys
									? 'The responder may ask for any key, one use at a time'
									: 'The responder sees only what’s allowed below'}
							</p>
							{#if gone}
								<p class="flex gap-1.5 text-sm font-medium text-bad-text">
									<Glyph shape="cross" class="mt-[0.2em] text-bad" /><span>
										{gone} No request can use its secrets until Firstline has it.
									</span>
								</p>
							{/if}
						</div>
						<div class="flex flex-wrap gap-2">
							<Button size="small" blocked={gone} onclick={() => test(s.name)}>Test login</Button>
							{@render controls('secretStores', i, !!list.managed?.['store/' + s.name], gone ?? loading)}
						</div>
					</div>
				{/each}
			</Section>
			<Section
				title="Secret access"
				help="Choose a stored name or a reference, then where it may go: addresses for requests, with the port if there is one, and runners for scripts. A request sent from a runner needs both. For a runner that isn't listed, an admin has to approve each script that gets the secret."
			>
				{#snippet actions()}<Button icon={Plus} onclick={() => edit('secrets')}>Allow a secret</Button>{/snippet}
				{#each list.secrets as s, i}
					{const used = $derived(list.requests.filter((r) => secretsOf(r).has(s.name)).map((r) => r.name))}
					<div class="row">
						<div class="min-w-0 grow basis-64 break-words">
							<strong>{s.name}</strong> · {s.store ? s.store + ' / ' + s.key : 'Firstline'}
							<p>{s.description}</p>
							<p class="font-mono text-sm">{s.hosts?.join(', ') || 'No hosts allowed'}</p>
							<p class="text-sm wrap-anywhere">
								{s.runners?.length ? 'Runners · ' + s.runners.join(', ') : 'No runners allowed'}
							</p>
							<p class="text-sm text-ink-2">{used.length ? 'Used by ' + used.join(', ') : 'No requests use it'}</p>
						</div>
						<div class="flex flex-wrap gap-2">
							{@render controls('secrets', i, !!list.managed?.['secret/' + s.name])}
						</div>
					</div>
				{/each}
			</Section>
		{:else}
			<Section title="Requests" help="Ask an app a question at a fixed address. The responder sees only the answer you choose.">
				{#snippet actions()}<Button icon={Plus} onclick={() => edit('requests')}>Add a request</Button>{/snippet}
				{#each list.requests as r, i}
					<div class="row" {@attach arrive(r.name)}>
						<div class="min-w-0 grow basis-64 break-words">
							<strong>{r.name}</strong> · {r.class} · {r.ask === 'policy' ? 'Follow policy' : 'Ask every time'}
							<p>{r.description}</p>
							<p class="font-mono text-sm break-words text-ink-2">{r.method} {r.url}</p>
							{#if r.runner}<p class="text-sm text-ink-2">Sent from {r.runner}</p>{/if}
							<FromPlugin from={pluginOf(r.name)} />
						</div>
						<div class="flex flex-wrap gap-2">
							<Button
								size="small"
								onclick={() => {
									turn += 1;
									trial = { row: r, revision: list.revision! };
									trying = true;
								}}
							>
								Try it
							</Button>
							{@render controls('requests', i, !!list.managed?.['request/' + r.name])}
						</div>
					</div>
				{/each}
			</Section>
		{/if}
	{/snippet}
</Loadable>
<Dialog bind:open title={labels[kind]} onclose={() => (turn += 1)}>
	{#if base}
		{#if kind === 'requests'}
			<RequestForm row={base.list.requests[index]} secrets={base.list.secrets} save={(r) => save(base!, kind, index, r)} />
		{:else if kind === 'secrets'}
			{const key = $derived(keyIn(base.list.secretStores, secret.store))}
			<div class="grid gap-4">
				<label>
					Source<select bind:value={secret.store}>
						<option value="">Firstline</option>{#each base.list.secretStores as s}<option value={s.name}>{s.name}</option>{/each}
					</select>
				</label>
				{#if secret.store}
					<label>Name<input bind:value={secret.name} /></label>
					<label>{key?.label ?? 'Key'} in the store<input aria-describedby="key-help" bind:value={secret.key} /></label>
					<p id="key-help" class="-mt-3 text-sm text-ink-2">{key?.help}</p>
				{:else}
					<label>
						Stored secret<select bind:value={secret.name}>
							<option value="">Choose a name</option>{#each stored as name}<option value={name}>{name}</option>{/each}
						</select>
					</label>
				{/if}
				<label>Description<input bind:value={secret.description} /></label>
				<label>Allowed hosts, separated by commas<input bind:value={hosts} placeholder="app.example:8443" /></label>
				<label>Allowed runners, separated by commas<input bind:value={runners} /></label>
				<Button
					look="primary"
					onclick={() =>
						save(base!, kind, index, {
							...secret,
							key: secret.store ? secret.key : '',
							runners: runners
								.split(',')
								.map((r) => r.trim())
								.filter(Boolean),
							hosts: hosts
								.split(',')
								.map((h) => h.trim())
								.filter(Boolean)
						})}
				>
					Save access
				</Button>
			</div>
		{:else}
			<StoreForm row={base.list.secretStores[index]} installed={base.list.installed} save={(s) => save(base!, kind, index, s)} />
		{/if}
	{/if}
</Dialog>
<Dialog bind:open={testing} title="Keys in {tested?.name}" onclose={() => (tested = undefined)}>
	<pre class="whitespace-pre-wrap break-all">{tested?.keys.map((k) => (k.name ? `${k.name}: ${k.key}` : k.key)).join('\n') ||
			'No keys found.'}</pre>
</Dialog>
<Dialog bind:open={trying} title="Try {trial?.row.name}">
	{#if trial}<Trial {...trial} />{/if}
</Dialog>

<style>
	.row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 0.6rem;
		padding: 0.9rem 0;
		border-top: 1px solid var(--line);
	}
	label {
		display: grid;
		gap: 0.3rem;
		min-width: 0;
	}
	input,
	select {
		min-width: 0;
		width: 100%;
		border: 1px solid var(--line-strong);
		background: var(--surface);
		padding: 0.55rem;
		border-radius: 0.3rem;
	}
</style>
