<script lang="ts">
	import { examples } from './examples.ts';
	import { whyNotFrom } from './runners.ts';
	import { readHeader, secretsIn, wayInWords, wayOf, waysOf, writeHeader, type HeaderDraft, type Way } from './template.ts';
	import { untrack } from 'svelte';
	import { shared } from '#lib/data/index.ts';
	import X from '@lucide/svelte/icons/x';
	import { Button, IconButton, Notice, invalid } from '#lib/ui/index.ts';
	import type { Request as NamedRequest, RequestSecret, AnswerField } from '#lib/api/index.ts';
	let { row, secrets, save }: { row?: NamedRequest; secrets: RequestSecret[]; save: (r: NamedRequest) => Promise<void> } =
		$props();
	const initial = untrack(() => row);
	let draft = $state<NamedRequest>({
		...(initial ?? { name: '', description: '', method: 'GET', url: '', class: 'read', ask: 'always' })
	});
	// The text itself is saved. Numbers can be longer than a browser counts.
	let body = $state(initial?.body ?? '');
	let headers = $state(Object.entries(initial?.headers ?? {}).map(([name, value]) => readHeader(name, value)));
	let args = $state(
		Object.entries(initial?.args ?? {}).map(([name, a]) => ({
			name,
			description: a.description,
			by: a.pattern ? 'pattern' : 'values',
			values: [...(a.values ?? [])],
			pattern: a.pattern ?? ''
		}))
	);
	let fields = $state<AnswerField[]>(initial?.answer?.fields?.map((f) => ({ ...f })) ?? []);
	let mode = $state(initial?.answer?.text ? 'text' : initial?.answer?.fields?.length ? 'fields' : 'status');
	let limit = $state<number | null>(initial?.answer?.limit ?? null);
	let sample = $state('');
	const paths = $derived(examples(sample));
	const runners = $derived(shared.runners.data);
	const senders = $derived(
		new Set([...(runners ?? []).filter((r) => !r.revokedAt).map((r) => r.name), ...(draft.runner ? [draft.runner] : [])])
	);
	const problem = $derived(
		draft.runner &&
			runners &&
			whyNotFrom(draft.runner, draft.url, headers.some((h) => h.secret) || secretsIn(body).size > 0, runners)
	);
	function choose(h: HeaderDraft, way: Way) {
		// A whole value may be a key somebody typed, so it doesn't stay as what goes before a secret.
		if (h.way === 'text') h.text = '';
		h.way = way;
	}
	async function submit() {
		if (new Set(headers.map((h) => h.name.toLowerCase())).size !== headers.length)
			throw invalid('headers', 'Give each header a different name.');
		if (new Set(args.map((a) => a.name)).size !== args.length) throw invalid('args', 'Give each argument a different name.');
		const blank = args.find((a) => a.by === 'values' && !a.values.length);
		if (blank) throw invalid('args', `Add a value for ${blank.name || 'the argument'}.`);
		try {
			if (body.trim()) JSON.parse(body);
		} catch {
			throw invalid('body', "The body isn't valid JSON.");
		}
		if (mode === 'fields' && !fields.length) throw invalid('answer', 'Choose a field to return.');
		const request = {
			...draft,
			body: body.trim() ? body : undefined,
			headers: Object.fromEntries(headers.map((h) => [h.name, writeHeader(h)])),
			args: Object.fromEntries(
				args.map((a) => [
					a.name,
					{ description: a.description, ...(a.by === 'pattern' ? { pattern: a.pattern } : { values: a.values }) }
				])
			),
			answer: mode === 'fields' ? { fields, ...(limit && { limit }) } : mode === 'text' ? { text: true } : {}
		};
		await save(request);
	}
</script>

<div class="grid gap-4">
	<label>Name<input bind:value={draft.name} placeholder="queue-length" /></label>
	<label>Description for the responder<input bind:value={draft.description} /></label>
	<label>
		Method<select bind:value={draft.method}>
			{#each ['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE'] as m}<option>{m}</option>{/each}
		</select>
	</label>
	<label>Fixed address<input bind:value={draft.url} placeholder="https://app.example/queues/{'{queue}'}" /></label>
	<label>
		Sent from<select bind:value={() => draft.runner ?? '', (name) => (draft.runner = name || undefined)}>
			<option value="">This server</option>
			{#each senders as name (name)}<option value={name}>{name}</option>{/each}
		</select>
	</label>
	{#if draft.runner}
		<p>The runner on that host sends it, to an address its own file lists. A secret needs that host among its runners too.</p>
		{#if problem}<Notice tone="warn" live>{problem}</Notice>{/if}
	{/if}
	<fieldset>
		<legend>Headers</legend>
		<p>Pick secrets by name. Keep credentials out of plain text.</p>
		{#each headers as h, i}
			{const names = $derived([...new Set([...secrets.map((s) => s.name), ...(h.secret ? [h.secret] : [])])])}
			<div class="group">
				<label>Header name<input bind:value={h.name} /></label>
				<label>
					What it holds<select value={wayOf(h)} onchange={(e) => choose(h, e.currentTarget.value as Way)}>
						{#each waysOf(h) as way (way)}<option value={way}>{wayInWords(way, h.secret)}</option>{/each}
					</select>
				</label>
				{#if wayOf(h) === 'text'}
					<label>Text<input bind:value={h.text} /></label>
				{:else}
					{#if wayOf(h) === 'after'}
						<label>Text before the secret<input bind:value={h.text} placeholder="Token " /></label>
						<p>It's sent as typed, so end it with a space if there should be one.</p>
					{/if}
					<label>
						Secret<select bind:value={h.secret}>
							<option value="">Choose a secret</option>
							{#each names as name (name)}
								{const about = $derived(secrets.find((s) => s.name === name))}
								<option value={name}>{[name, about?.description || about?.hosts?.join(', ')].filter(Boolean).join(' · ')}</option>
							{/each}
						</select>
					</label>
					{#if wayOf(h) === 'Basic'}<p>Store it as user:password. Firstline encodes the pair.</p>{/if}
					{#if !secrets.length}<p>Allow a secret under Settings → Secrets first.</p>{/if}
				{/if}
				<Button size="small" onclick={() => headers.splice(i, 1)}>Remove header</Button>
			</div>
		{/each}
		<Button size="small" onclick={() => headers.push({ name: 'Authorization', way: 'Bearer', secret: '', text: '' })}>
			Add header
		</Button>
	</fieldset>
	<label>JSON body, optional<textarea rows="3" bind:value={body}></textarea></label>
	<fieldset>
		<legend>Arguments</legend>
		<p>Use {'{name}'} for one path segment, a query value or inside a JSON string.</p>
		{#each args as a, i}
			<div class="group">
				<label>Argument name<input bind:value={a.name} /></label>
				<label>Description<input bind:value={a.description} /></label>
				<label>
					What it can be<select bind:value={a.by}>
						<option value="values">One of a list of values</option>
						<option value="pattern">Anything that matches a pattern</option>
					</select>
				</label>
				{#if a.by === 'pattern'}
					<label>Pattern for the whole value<input bind:value={a.pattern} /></label>
				{:else}
					{#each a.values as _, n}
						<div class="flex gap-2">
							<input aria-label="Value {n + 1}" placeholder="Empty" bind:value={a.values[n]} />
							<IconButton icon={X} label="Remove value {n + 1}" onclick={() => void a.values.splice(n, 1)} />
						</div>
					{/each}
					<Button size="small" onclick={() => a.values.push('')}>Add value</Button>
				{/if}
				<Button size="small" onclick={() => args.splice(i, 1)}>Remove argument</Button>
			</div>
		{/each}
		<Button size="small" onclick={() => args.push({ name: '', description: '', by: 'values', values: [''], pattern: '' })}>
			Add argument
		</Button>
	</fieldset>
	<label>
		What comes back<select bind:value={mode}>
			<option value="status">Status and duration only</option><option value="fields">Selected JSON fields</option><option
				value="text"
			>
				Up to 4 KiB of text
			</option>
		</select>
	</label>
	{#if mode === 'fields'}
		<label>Sample answer<textarea rows="4" bind:value={sample}></textarea></label>
		<p>The sample stays in this browser. Tick fields to include them.</p>
		{#if sample && !paths.length}<p role="status">Paste a JSON object or list with fields to choose.</p>{/if}
		{#each paths as path}
			<label class="choice">
				<input
					type="checkbox"
					checked={fields.some((f) => f.path === path)}
					onchange={(e) => {
						if (e.currentTarget.checked) fields.push({ name: path, path });
						else fields = fields.filter((f) => f.path !== path);
					}}
				/>{path}
			</label>
		{/each}
		{#each fields as f, i}
			<div class="group">
				<label>Name<input bind:value={f.name} /></label><label>
					Path<input bind:value={f.path} placeholder="queues.*.length" />
				</label>
				<Button size="small" onclick={() => fields.splice(i, 1)}>Remove field</Button>
			</div>
		{/each}
		<Button size="small" onclick={() => fields.push({ name: '', path: '' })}>Add field</Button>
		<label>Item limit<input type="number" min="1" max="100" placeholder="20" bind:value={limit} /></label>
	{/if}
	<label>
		Class<select bind:value={draft.class}>
			<option value="read">Read</option><option value="operate">Operate</option><option value="write">Write</option>
		</select>
	</label>
	<label>
		Approval<select bind:value={draft.ask}>
			<option value="always">Ask every time</option><option value="policy">Follow policy</option>
		</select>
	</label>
	<p>
		{draft.ask === 'policy'
			? 'A rule or standing approval may let this run without asking.'
			: "Someone must approve each call the responder makes, even when policy would allow it. An app report that sends it doesn't ask."}
	</p>
	<Button look="primary" onclick={submit}>Save request</Button>
</div>

<style>
	label,
	fieldset,
	.group {
		display: grid;
		gap: 0.4rem;
		min-width: 0;
	}
	legend {
		font-weight: 700;
	}
	.group {
		padding: 0.75rem 0;
		border-top: 1px solid var(--line);
	}
	.choice {
		display: flex;
		gap: 0.5rem;
		overflow-wrap: anywhere;
	}
	p {
		color: var(--ink-2);
		font-size: 0.93rem;
	}
	input:not([type='checkbox']),
	textarea,
	select {
		min-width: 0;
		width: 100%;
		border: 1px solid var(--line-strong);
		background: var(--surface);
		padding: 0.55rem;
		border-radius: 0.3rem;
	}
</style>
