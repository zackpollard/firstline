<script lang="ts">
	import { resolve } from '$app/paths';
	import { api, call, type AuditEntry } from '#lib/api/index.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { auditAction, auditDetails, nameInData } from '#lib/people/audit.ts';
	import { Button, Empty, Loadable, PageTitle, Section, Select, Time, Who } from '#lib/ui/index.ts';

	const PAGE = 50;
	const load = (before?: number, signal?: AbortSignal) =>
		call(api.GET('/api/v1/audit', { params: { query: { limit: PAGE, ...(before && { before }) } }, ...(signal && { signal }) }));
	const newest = resource((signal) => load(undefined, signal), {
		on: ['settings.changed', 'components.changed', 'runner.changed', 'maintenance.changed'],
		every: 2_000
	});
	const oncall = resource((signal) => call(api.GET('/api/v1/oncall', { signal })), { on: ['settings.changed'] });

	let older = $state.raw<AuditEntry[]>([]);
	let ended = $state(false);
	const entries = $derived.by(() => {
		const known = new Set((newest.data ?? []).map((e) => e.seq));
		return [...(newest.data ?? []), ...older.filter((e) => !known.has(e.seq))];
	});
	async function more() {
		const found = await load(entries.at(-1)?.seq);
		older = [...older, ...found];
		ended = found.length < PAGE;
	}

	let by = $state('');
	const shown = $derived(entries.filter((e) => !by || (e.actor.kind === 'user' ? e.actor.id === by : e.actor.kind === by)));
	const people = $derived([
		{ value: '', label: 'Everyone' },
		...(shared.users.data ?? []).map((u) => ({ value: u.id, label: u.name })),
		{ value: 'token', label: 'API tokens' },
		{ value: 'system', label: 'Firstline' }
	]);
	/** What an entry is about, while that still exists. Entries hold only its ID. */
	function object(entry: AuditEntry): string | undefined {
		const find = (list: readonly { id: string; name: string }[] | undefined) =>
			list?.find((it) => it.id === entry.objectId)?.name;
		switch (entry.objectKind) {
			case 'user':
				return find(shared.users.data);
			case 'component':
				return find(shared.components.data);
			case 'group':
				return find(shared.groups.data);
			case 'runner':
				return find(shared.runners.data);
			case 'rota':
				return find(oncall.data?.rotas);
			case 'escalation':
				return find(oncall.data?.policies);
			case 'secret':
				return entry.objectId;
			default:
				return undefined;
		}
	}
	const links: Partial<Record<string, (id: string) => string>> = {
		component: (id) => resolve(`components/${id}`),
		maintenance: (id) => resolve(`maintenance/${id}`)
	};
	const gone = (entry: AuditEntry) => entry.action.endsWith('.delete') || entry.action.endsWith('.revoke');
</script>

<PageTitle title="Audit log · Settings" />
<Section title="Audit log" help="Who changed what in Firstline, kept for good. What was done in incidents is in their timelines.">
	{#snippet actions()}<Select label="By whom" bind:value={by} options={people} class="w-56 max-sm:w-full" />{/snippet}
	<Loadable from={newest}>
		{#snippet children()}
			{#if shown.length}
				<ul class="divide-y divide-line border-y border-line">
					{#each shown as entry (entry.seq)}
						{const said = $derived(auditAction(entry, nameInData(entry.data) ?? object(entry)))}
						{const link = $derived(gone(entry) ? undefined : links[entry.objectKind]?.(entry.objectId))}
						{const details = $derived(auditDetails(entry.data))}
						<li class="gap-x-6 py-2.5 sm:grid sm:grid-cols-[8.5rem_1fr]">
							<span class="text-ink-2 max-sm:text-sm"><Time at={entry.createdAt} as="full" /></span>
							<div class="min-w-0">
								<p>
									<strong class="font-semibold"><Who actor={entry.actor} /></strong>
									{said.before}{#if said.name && link}<a class="link font-semibold" href={link}>
											{visible(said.name)}
										</a>{:else if said.name}<strong class="font-semibold">{visible(said.name)}</strong>{/if}{said.after}
								</p>
								{#if details.length}
									<p class="text-sm break-words text-ink-2">
										{details.map(([key, value]) => `${visible(key)}: ${visible(value)}`).join(', ')}
									</p>
								{/if}
							</div>
						</li>
					{/each}
				</ul>
			{:else}
				<Empty title={entries.length ? 'Nothing by them' : 'Nothing has been changed yet'}>
					{#if entries.length}Not among the {entries.length} most recent changes. Look further back below.
					{:else}Every change to settings, people, rules and hosts shows up here.{/if}
				</Empty>
			{/if}
			{#if !ended && entries.length >= PAGE}<div class="mt-6"><Button onclick={more}>Show older ones</Button></div>{/if}
		{/snippet}
	</Loadable>
</Section>
