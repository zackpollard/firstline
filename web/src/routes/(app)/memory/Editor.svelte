<script lang="ts">
	import { untrack } from 'svelte';
	import { SvelteMap } from 'svelte/reactivity';
	import {
		api,
		call,
		ApiError,
		type Incident,
		type Memory,
		type MemoryDetail,
		type MemoryTarget,
		type NewMemoryLink
	} from '#lib/api/index.ts';
	import { names, resource, shared, refreshMemories } from '#lib/data/index.ts';
	import { difference, kindOptions, relations } from '#lib/config/memory.ts';
	import { visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Field, Form, form, Input, Notice, Picker, Select, Textarea, toast, invalid } from '#lib/ui/index.ts';
	let {
		data,
		slug,
		refresh,
		ondone,
		oncancel
	}: {
		data?: MemoryDetail;
		slug?: string | null;
		refresh?: () => Promise<void>;
		ondone: (m: Memory) => unknown;
		oncancel: () => void;
	} = $props();
	const original = untrack(() => data?.memory);
	const links: MemoryTarget[] = untrack(
		() => data?.links.filter((l) => l.fromId === original?.id).map(({ relation, targetId }) => ({ relation, targetId })) ?? []
	);
	const start = {
		title: original?.title ?? '',
		body: original?.body ?? '',
		kind: original?.kind ?? 'fact',
		components: original?.components ?? untrack(() => (slug ? [slug] : [])),
		links,
		incidentId: ''
	};
	let saved: Memory;
	const it = form(start, async ({ links: next, incidentId, ...fields }) => {
		if (next.some((l) => l.relation === 'supersedes' && l.targetId && !l.targetId.startsWith('mem_')))
			throw invalid('links', 'Only a memory can replace another memory.');
		if (next.some((l) => !l.targetId)) throw invalid('links', 'Choose what to link to or remove the empty link.');
		try {
			saved = original
				? await call(
						api.PUT('/api/v1/memories/{id}', {
							params: { path: { id: original.id } },
							body: {
								...fields,
								version: original.version,
								addLinks: difference(next, links).map(withVersion),
								removeLinks: difference(links, next)
							}
						})
					)
				: await call(
						api.POST('/api/v1/memories', { body: { ...fields, links: next.map(withVersion), ...(incidentId && { incidentId }) } })
					);
		} catch (e) {
			if (e instanceof ApiError && e.status === 409) await Promise.all([refresh?.(), shared.memories.refresh()]);
			throw e;
		}
		await refreshMemories();
		toast.ok('Memory saved.');
	});
	// From the first press until this is gone. What someone types meanwhile would not be saved.
	let leaving = $state(false);

	// Saving retires what this replaces, so that has to be the version someone read when they chose it.
	const replaced = (list: MemoryTarget[]) => difference(list, links).filter((l) => l.relation === 'supersedes' && l.targetId);
	const active = (id: string) => shared.memories.data?.find((m) => m.id === id);
	const chosen = new SvelteMap<string, Memory>();
	$effect(() => {
		const ids = new Set(replaced(it.values.links).map((l) => l.targetId));
		for (const id of untrack(() => [...chosen.keys()])) if (!ids.has(id)) chosen.delete(id);
		for (const id of ids) {
			const now = active(id);
			if (now && !untrack(() => chosen.has(id))) chosen.set(id, now);
		}
	});
	const newer = (id: string) => {
		const now = active(id);
		return now && chosen.has(id) && now.version !== chosen.get(id)!.version ? now : undefined;
	};
	const withVersion = (link: MemoryTarget): NewMemoryLink => {
		const read = link.relation === 'supersedes' && chosen.get(link.targetId);
		return read ? { ...link, version: read.version } : link;
	};
	const books = shared.runbooks;
	const incidents = resource((signal) => call(api.GET('/api/v1/incidents', { params: { query: { limit: 50 } }, signal })), {
		on: ['incident.*'],
		keep: true
	});
	let older = $state.raw<Incident[]>([]);
	let end = $state(false);
	async function loadOlder() {
		const before = (older.at(-1) ?? incidents.data?.at(-1))?.number;
		if (!before) return;
		const batch = await call(api.GET('/api/v1/incidents', { params: { query: { before, limit: 50 } } }));
		older = [...older, ...batch];
		end = batch.length < 50;
	}
	const sources = $derived(
		[...new Map([...(incidents.data ?? []), ...older].map((i) => [i.id, i])).values()].map((i) => ({
			label: '#' + i.number + ' ' + visible(i.title) + (i.mergedInto ? ` · Merged into #${i.mergedInto.number}` : ''),
			value: i.id
		}))
	);
	const options = $derived([
		...(shared.memories.data ?? [])
			.filter((m) => m.id !== original?.id)
			.map((m) => ({ value: m.id, label: visible(m.title), help: 'Memory' })),
		...sources,
		...(books.data ?? []).map((b) => ({ value: b.id, label: visible(b.title), help: 'Runbook' }))
	]);
	const stale = $derived(data?.memory.version !== original?.version);
</script>

<Form
	class="max-w-2xl"
	of={it}
	guard
	submit="Save memory"
	blocked={!session.can('responder') && 'This needs the responder role'}
	{oncancel}
	ondone={async () => {
		leaving = true;
		try {
			await ondone(saved);
		} finally {
			leaving = false;
		}
	}}
>
	{#if stale && data}
		<Notice live tone="warn" title="Someone else saved first">
			Your draft is below. Copy what you want to keep, then cancel to read the latest version.
			<p class="mt-2 wrap-anywhere">{visible(data.memory.title)} — {visible(data.memory.body)}</p>
		</Notice>
	{/if}
	<fieldset disabled={it.busy || leaving} class="flex min-w-0 flex-col gap-5">
		<Field name="title" label="Title"><Input bind:value={it.values.title} /></Field>
		<Field name="kind" label="Kind"><Select bind:value={it.values.kind} options={kindOptions} /></Field>
		<Field
			name="body"
			label="What you learned"
			help="Write one observation. Leave out secrets and put instructions in a runbook."
		>
			<Textarea rows={7} bind:value={it.values.body} />
		</Field>
		<Field optional name="components" label="Components">
			<Picker
				multiple
				bind:value={it.values.components}
				options={(shared.components.data ?? []).map((c) => ({ label: c.name, value: c.slug }))}
			/>
		</Field>
		{#if !original}<Field optional name="incidentId" label="From incident" help="This stays with the memory.">
				<Picker bind:value={it.values.incidentId} options={[{ value: '', label: 'No incident' }, ...sources]} />
			</Field>{/if}
		{#each it.values.links as link, i}
			<div class="grid grid-cols-1 items-end gap-2 sm:grid-cols-[9rem_minmax(0,1fr)_auto]">
				<Field name={`links[${i}].relation`} label="Relation">
					<Select
						bind:value={link.relation}
						options={Object.entries(relations).map(([value, text]) => ({ value, label: text[0]! }))}
					/>
				</Field>
				<Field name={`links[${i}].targetId`} label="Memory, incident or runbook">
					<Picker
						bind:value={link.targetId}
						options={link.relation === 'supersedes' ? options.filter((o) => o.value.startsWith('mem_')) : options}
					/>
				</Field>
				<Button onclick={() => void it.values.links.splice(i, 1)}>Remove link</Button>
			</div>
			{#if replaced([link]).length}
				{const now = $derived(newer(link.targetId))}
				{#if now}
					<Notice live tone="warn" title="The memory you chose to replace has changed">
						Read what it says now. Saving retires it for good.
						<p class="mt-2 wrap-anywhere">{visible(now.title)} — {visible(now.body)}</p>
						<p class="mt-1 text-sm">
							{now.confirmedAt ? `Confirmed by ${names.user(now.confirmedBy?.id ?? '')}` : 'Not confirmed yet'}
						</p>
						{#snippet actions()}
							<Button
								size="small"
								onclick={() => {
									chosen.set(now.id, now);
									it.errors = {};
									it.message = undefined;
								}}
							>
								Replace it as it is now
							</Button>
						{/snippet}
					</Notice>
				{:else}
					<Notice tone="warn">Saving retires the memory this replaces. Removing the link later won't bring it back.</Notice>
				{/if}
			{/if}
		{/each}
		<div class="flex flex-wrap gap-2">
			<Button onclick={() => void it.values.links.push({ relation: 'relates_to', targetId: '' })}>Add link</Button>
			{#if incidents.data?.length === 50 && !end}<Button onclick={loadOlder}>Load older incidents</Button>{/if}
		</div>
		{#if incidents.error || books.error || shared.memories.error || shared.components.error}<Notice tone="warn">
				{(incidents.error ?? books.error ?? shared.memories.error ?? shared.components.error)?.message}
			</Notice>{/if}
		<p class="text-sm text-ink-2">Saving new or changed text, kind or components confirms the memory in your name.</p>
	</fieldset>
</Form>
