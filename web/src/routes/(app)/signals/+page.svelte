<script lang="ts">
	import BookOpen from '@lucide/svelte/icons/book-open';
	import FolderInput from '@lucide/svelte/icons/folder-input';
	import KeyRound from '@lucide/svelte/icons/key-round';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Power from '@lucide/svelte/icons/power';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { resolve } from '$app/paths';
	import { api, call, type Source } from '#lib/api/index.ts';
	import { byline, missing, nameOf, providerOf } from '#lib/config/catalog.ts';
	import { loadChecks, loadSources } from '#lib/config/load.ts';
	import { plural, visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		confirm,
		Empty,
		Glyph,
		Loadable,
		Managed,
		Menu,
		Notice,
		PageTitle,
		Section,
		Sheet,
		Status,
		Table,
		Time,
		toast,
		type MenuItem
	} from '#lib/ui/index.ts';
	import SourceForm from './SourceForm.svelte';
	import SourceSetup from './SourceSetup.svelte';

	const sources = loadSources();
	const checks = loadChecks();

	let adding = $state(false);
	let editing = $state.raw<Source>();
	/** The open instructions. The address is only there right after it was made, and gone for good afterwards. */
	let setup = $state.raw<{ id: string; url?: string; before?: string | null }>();

	const setupSource = $derived(sources.data?.find((s) => s.id === setup?.id));
	const own = $derived((id: string) => (checks.data ?? []).filter((c) => c.sourceId === id));
	const at = (id: string) => ({ params: { path: { id } } });

	async function replaceAddress(source: Source) {
		let url = '';
		const done = await confirm({
			title: `Replace the address of ${source.name}?`,
			body: `The old one stops working at once. Nothing from ${source.name} arrives until you've put the new one in.`,
			action: 'Replace address',
			danger: true,
			run: async () => ({ url } = await call(api.POST('/api/v1/sources/{id}/rotate', at(source.id))))
		});
		if (!done) return;
		setup = { id: source.id, url, before: source.lastSeenAt };
		await sources.refresh();
	}

	// The list on the page may not be here yet, and "it has no checks" must not be a guess.
	const countChecks = async (source: Source) =>
		(await call(api.GET('/api/v1/checks', { params: { query: { sourceId: source.id } } }))).length;

	async function turn(source: Source, enabled: boolean) {
		const run = async () => {
			await call(api.PATCH('/api/v1/sources/{id}', { ...at(source.id), body: { enabled } }));
			await Promise.all([sources.refresh(), checks.refresh()]);
		};
		if (enabled) {
			await run();
			toast.ok(`${source.name} is on. Its checks fill in as it reports.`);
			return;
		}
		const count = await countChecks(source);
		const off = await confirm({
			title: `Turn off ${source.name}?`,
			body: `Firstline refuses its messages, and ${count === 1 ? 'its check becomes' : `its ${count} checks become`} unknown, so nothing from it opens an incident. You can turn it on again with the same address.`,
			action: 'Turn off',
			run
		});
		if (off) toast.ok(`${source.name} is off.`);
	}

	async function remove(source: Source) {
		const [rules, count] = await Promise.all([call(api.GET('/api/v1/check-rules')), countChecks(source)]);
		const placing = rules.filter((r) => r.sourceId === source.id).length;
		const gone = await confirm({
			title: `Delete ${source.name}?`,
			effects: [
				count
					? `Its ${plural(count, 'check')} and everything they reported are deleted. This can't be undone.`
					: "It has no checks. This can't be undone.",
				...(placing ? [`${plural(placing, 'rule')} for its checks ${placing === 1 ? 'is' : 'are'} deleted too.`] : []),
				'Its address stops working, so remove it from the other tool as well.'
			],
			action: 'Delete source',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/sources/{id}', at(source.id)));
				await Promise.all([sources.refresh(), checks.refresh()]);
			}
		});
		if (gone) toast.ok(`${source.name} deleted.`);
	}

	/** Why nothing it sends counts, when this version can't read it. */
	const unusable = (source: Source) => {
		const why = missing('sources', source.kind);
		return why && `${why} Its messages are refused until Firstline has it, or you delete it.`;
	};

	const menu = (source: Source): (MenuItem | 'line')[] => {
		const managed = source.managed && 'It comes from your config files';
		return [
			{
				label: 'How to set it up',
				icon: BookOpen,
				blocked: missing('sources', source.kind),
				run: () => (setup = { id: source.id })
			},
			{ label: 'Edit', icon: Pencil, needs: 'admin', blocked: managed, run: () => (editing = source) },
			...(providerOf('importers', source.kind)
				? [
						{
							label: 'Move its monitors here',
							icon: FolderInput,
							needs: 'admin' as const,
							href: `${resolve('signals/monitors/import')}?kind=${source.kind}`
						}
					]
				: []),
			{ label: 'Replace the address', icon: KeyRound, needs: 'admin', blocked: managed, run: () => replaceAddress(source) },
			{
				label: source.enabled ? 'Turn off' : 'Turn on',
				icon: Power,
				needs: 'admin',
				blocked: managed,
				run: () => turn(source, !source.enabled)
			},
			...(session.can('admin')
				? (['line', { label: 'Delete', icon: Trash2, danger: true, blocked: managed, run: () => remove(source) }] as const)
				: [])
		];
	};
</script>

<PageTitle title="Sources · Signals" />

{#snippet name(source: Source)}
	<span class="font-semibold">{source.name}</span>
	{const problem = $derived(unusable(source) ?? source.lastError)}
	{#if source.managed}<Managed />{/if}
	{#if problem}
		<span class="mt-1 flex max-w-sm gap-1.5 text-sm font-normal whitespace-normal text-warn-text">
			<Glyph shape="warn" class="mt-[0.2em] text-warn" />{visible(problem)}
		</span>
	{/if}
{/snippet}
{#snippet kind(source: Source)}
	{const by = $derived(byline(providerOf('sources', source.kind)))}
	{nameOf('sources', source.kind)}
	{#if by}<span class="block text-sm text-ink-2">{by}</span>{/if}
{/snippet}
{#snippet heard(source: Source)}
	{#if source.lastSeenAt}<Time at={source.lastSeenAt} />
	{:else if !source.enabled || unusable(source)}Never
	{:else}<button type="button" class="link font-semibold" onclick={() => (setup = { id: source.id })}>
			Nothing yet, see how to set it up
		</button>{/if}
{/snippet}
{#snippet count(source: Source)}
	{const list = $derived(own(source.id))}
	{#if list.length}
		<a href="{resolve('signals/checks')}?source={source.id}" class="link">
			{plural(list.length, 'check')}
		</a>
	{:else if checks.data}None yet{/if}
{/snippet}
{#snippet trouble(source: Source)}
	{const firing = $derived(own(source.id).filter((c) => c.state === 'firing' && !c.muted).length)}
	{#if !source.enabled}Off
	{:else if firing}<Status group="checkState" value="firing" label="{firing} firing" />
	{:else if own(source.id).length}Nothing firing
	{:else if checks.data}No checks yet{/if}
{/snippet}
{#snippet connect()}
	{#if session.can('admin')}<Button look="primary" icon={Plus} onclick={() => void (adding = true)}>Connect a source</Button>{/if}
{/snippet}
{#snippet more(source: Source)}
	<Menu label="More for {source.name}" items={menu(source)} />
{/snippet}

<Section
	title="Sources"
	help="Tools that already watch things and tell Firstline when one breaks or recovers."
	count={sources.data?.filter((s) => s.kind !== 'builtin').length || undefined}
>
	{#snippet actions()}{#if sources.data?.some((s) => s.kind !== 'builtin')}{@render connect()}{/if}{/snippet}
	<Loadable from={sources}>
		{#snippet children(list)}
			{const connected = $derived(list.filter((s) => s.kind !== 'builtin'))}
			{const builtin = $derived(list.find((s) => s.kind === 'builtin'))}
			{#if connected.length}
				{#if checks.error}
					<Notice tone="warn" class="mb-5">
						What they watch {checks.data ? 'may be out of date' : "couldn't be loaded"}. {checks.error.message}
						{#snippet actions()}<Button size="small" onclick={() => checks.refresh()}>Try again</Button>{/snippet}
					</Notice>
				{/if}
				<Table
					rows={connected}
					key={(s) => s.id}
					label="Sources"
					dimmed={(s) => !s.enabled}
					actions={more}
					columns={[
						{ label: 'Name', cell: name, sort: (s) => s.name },
						{ label: 'Tool', cell: kind, sort: (s) => nameOf('sources', s.kind) },
						{ label: 'Last heard', cell: heard, sort: (s) => s.lastSeenAt ?? '' },
						{ label: 'Watches', cell: count, sort: (s) => own(s.id).length },
						{ label: 'Now', cell: trouble, sort: (s) => -own(s.id).filter((c) => c.state === 'firing').length }
					]}
				/>
			{:else}
				<Empty title="Nothing is connected yet">
					If something like Netdata or Alertmanager already watches things, connect it: everything it reports turns up here by
					itself. Firstline watches websites, machines and jobs on its own, under
					<a href={resolve('signals/monitors')} class="link">Monitors</a>, and can take them over from Uptime Kuma and
					Healthchecks.
					{#snippet actions()}{@render connect()}{/snippet}
				</Empty>
			{/if}
			{#if connected.length && builtin && checks.data}
				<p class="mt-4 text-ink-2">
					Firstline also watches {plural(own(builtin.id).length, 'thing')} itself, under
					<a href={resolve('signals/monitors')} class="link">Monitors</a>.
				</p>
			{/if}
		{/snippet}
	</Loadable>
</Section>

<Sheet bind:open={adding} title="Connect a source">
	<SourceForm
		oncreated={async (made) => {
			await sources.refresh();
			adding = false;
			setup = { id: made.source.id, url: made.url };
		}}
		oncancel={() => (adding = false)}
	/>
</Sheet>
<Sheet bind:open={() => !!editing, (open) => !open && (editing = undefined)} title="Edit {editing?.name ?? ''}">
	{#if editing}
		<SourceForm
			source={editing}
			onsaved={() => {
				editing = undefined;
				void sources.refresh();
			}}
			oncancel={() => (editing = undefined)}
		/>
	{/if}
</Sheet>
<Sheet
	bind:open={() => !!setupSource, (open) => !open && (setup = undefined)}
	title="Set up {setupSource?.name ?? ''}"
	size="wide"
>
	{#if setupSource}
		<SourceSetup
			source={setupSource}
			url={setup?.url}
			before={setup?.before ?? null}
			refresh={sources.refresh.bind(sources)}
			onreplace={() => replaceAddress(setupSource)}
			onclose={() => (setup = undefined)}
		/>
	{/if}
</Sheet>
