<script lang="ts">
	import X from '@lucide/svelte/icons/x';
	import { SvelteSet } from 'svelte/reactivity';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, call, type Check, type Component } from '#lib/api/index.ts';
	import CheckSheet from '#lib/config/CheckSheet.svelte';
	import Chips from '#lib/config/Chips.svelte';
	import ChosenBar from '#lib/config/ChosenBar.svelte';
	import {
		byTrouble,
		madeByUs,
		filterChecks,
		likelyComponent,
		readFilter,
		whyIgnored,
		writeFilter,
		type CheckFilter,
		type StateFilter
	} from '#lib/config/checks.ts';
	import { loadChecks, loadSources } from '#lib/config/load.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { plural, visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		Checkbox,
		Empty,
		IconButton,
		Loadable,
		Managed,
		PageTitle,
		SearchInput,
		Section,
		Select,
		Status,
		Table,
		Time,
		toast
	} from '#lib/ui/index.ts';
	import { words } from '#lib/words.ts';
	import ChangeChecks from './ChangeChecks.svelte';

	const PAGE = 100;

	const checks = loadChecks();
	const sources = loadSources();

	const admin = $derived(session.can('admin'));
	/** On phones the rest of a row goes under the check's name, and not under the box beside it. */
	const beside = $derived(admin ? '@max-xl:pl-7.5!' : '');
	const filter = $derived(readFilter(page.url.searchParams));
	const filtering = $derived(!!writeFilter(filter));
	const set = (changes: Partial<CheckFilter>) => {
		limit = PAGE;
		const query = writeFilter({ ...filter, ...changes });
		return goto(`${resolve('signals/checks')}${query}`, { replace: true, reset: false });
	};

	let limit = $state(PAGE);
	let opened = $state<string>();
	let changing = $state(false);
	const chosen = new SvelteSet<string>();

	const all = $derived(checks.data ?? []);
	const withoutState = $derived(filterChecks(all, { ...filter, state: '' }));
	const shown = $derived(byTrouble(filterChecks(all, filter)));
	const loose = $derived(shown.filter((c) => !c.componentId && !madeByUs(c)));
	const own = $derived(shown.filter((c) => !c.componentId && madeByUs(c)));
	const placed = $derived(shown.filter((c) => c.componentId));
	// What's selected but filtered away stays selected, though nothing happens to what can't be seen.
	const selected = $derived(shown.filter((c) => chosen.has(c.id)));

	const states = $derived(
		(['', 'firing', 'unknown', 'ok', 'muted'] as StateFilter[]).map((value) => ({
			value,
			label: value === '' ? 'All' : value === 'muted' ? 'Muted' : words.checkState[value].label,
			count: filterChecks(withoutState, { search: '', source: '', component: '', state: value }).length,
			...(value && value !== 'muted' && { mark: words.checkState[value] })
		}))
	);

	const likely = $derived(new Map(loose.map((c) => [c.id, likelyComponent(c, shared.components.data ?? [])])));
	const sameGuess = $derived.by(() => {
		const guesses = new Set(selected.map((c) => likely.get(c.id)?.id));
		return guesses.size === 1 ? [...guesses][0] : undefined;
	});
	const sourceName = (id: string) => sources.data?.find((s) => s.id === id)?.name ?? '…';
	const reload = () => Promise.all([checks.refresh(), shared.components.refresh(), shared.overview.refresh()]);

	async function place(check: Check, component: Component) {
		const ids = [check.id];
		await call(api.PATCH('/api/v1/checks', { body: { ids, edit: { componentId: component.id } } }));
		toast.ok(`${check.name} now belongs to ${component.name}.`, {
			label: 'Undo',
			run: async () => {
				// Back to following the rules too, if that's what it did.
				const edit = { componentId: '', ...(!check.configured && { configured: false as const }) };
				await call(api.PATCH('/api/v1/checks', { body: { ids, edit } }));
				await reload();
			}
		});
		await reload();
	}

	function choose(check: Check, on: boolean) {
		if (on) chosen.add(check.id);
		else chosen.delete(check.id);
	}
	function chooseAll(list: readonly Check[], on: boolean) {
		for (const check of list) if (!check.managed) choose(check, on);
	}
</script>

<PageTitle title="Checks · Signals" />

{#snippet name(check: Check)}
	<!-- Aligned by their text, so the box doesn't push the name out of line with the other columns. -->
	<div class="flex items-baseline gap-3">
		{#if admin}
			<Checkbox
				bare
				label="Select {check.name}"
				disabled={check.managed}
				bind:checked={() => chosen.has(check.id), (on) => choose(check, on)}
				class="relative top-[0.22em] pointer-coarse:-m-2 pointer-coarse:p-2"
			/>
		{/if}
		<div class="min-w-0">
			<button type="button" class="link text-left font-semibold wrap-anywhere" onclick={() => (opened = check.id)}>
				{visible(check.name)}
			</button>
			{#if check.managed}<Managed />{/if}
			{#if check.summary && check.state === 'firing'}
				<span class="block text-sm font-normal wrap-anywhere text-ink-2">{visible(check.summary)}</span>
			{/if}
		</div>
	</div>
{/snippet}
{#snippet state(check: Check)}
	<Status group="checkState" value={check.state} />
	<!-- Phones have no room for these two as columns. -->
	<span class="hidden text-sm text-ink-2 @max-xl:inline">
		<Time at={check.stateSince} as="lasting" />, {sourceName(check.sourceId)}
	</span>
	{#if check.muted || (check.state === 'firing' && whyIgnored(check))}
		<span class="block text-sm text-ink-2">{whyIgnored(check)}</span>
	{/if}
{/snippet}
{#snippet said(check: Check)}
	{#if check.state !== 'firing'}<span class="text-ink-2">{visible(check.summary)}</span>{/if}
{/snippet}
{#snippet since(check: Check)}<Time at={check.stateSince} />{/snippet}
{#snippet source(check: Check)}{sourceName(check.sourceId)}{/snippet}
{#snippet component(check: Check)}
	{#if check.componentId}
		<a href={resolve(`components/${check.componentId}`)} class="link">
			{names.component(check.componentId)}
		</a>
	{:else}None{/if}
{/snippet}
{#snippet guess(check: Check)}
	{const best = $derived(likely.get(check.id))}
	<span class="flex flex-wrap gap-2">
		{#if best && !check.managed}
			<Button size="small" onclick={() => place(check, best)}>It's {best.name}</Button>
		{/if}
		{#if !check.managed}
			<Button size="small" look={best ? 'quiet' : 'plain'} onclick={() => void (opened = check.id)}>
				{best ? 'Something else' : 'Choose'}
			</Button>
		{/if}
	</span>
{/snippet}

{#snippet selectAll(list: readonly Check[])}
	{const free = $derived(list.filter((c) => !c.managed))}
	{const every = $derived(free.length > 0 && free.every((c) => chosen.has(c.id)))}
	{#if admin && free.length > 1}
		<Button size="small" look="quiet" onclick={() => chooseAll(free, !every)}>
			{every ? 'Select none' : `Select all ${free.length}`}
		</Button>
	{/if}
{/snippet}

<Loadable from={checks} rows={10}>
	{#snippet children()}
		{#if all.length}
			<div class="mb-7 space-y-3">
				<Chips value={filter.state} label="Filter by state" options={states} onchange={(state) => set({ state })} />
				<div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
					<SearchInput bind:value={() => filter.search, (search) => void set({ search })} label="Find a check" />
					<Select
						label="Source"
						bind:value={() => filter.source, (source) => void set({ source })}
						options={[{ value: '', label: 'Every source' }, ...(sources.data ?? []).map((s) => ({ value: s.id, label: s.name }))]}
					/>
					<Select
						label="Component"
						bind:value={() => filter.component, (component) => void set({ component })}
						options={[
							{ value: '', label: 'Any component, or none' },
							{ value: 'none', label: 'No component' },
							...(shared.components.data ?? []).map((c) => ({ value: c.id, label: c.name }))
						]}
					/>
				</div>
			</div>

			{#if selected.length}
				<ChosenBar label="Selected checks" text="{plural(selected.length, 'check')} selected">
					<Button look="primary" blocked={selected.length > 500 && 'Select 500 at most'} onclick={() => void (changing = true)}>
						Change {selected.length === 1 ? 'it' : 'them'}
					</Button>
					<IconButton icon={X} label="Select none" onclick={() => chosen.clear()} />
				</ChosenBar>
			{/if}

			<div class="space-y-10">
				{#if loose.length}
					{#snippet actions()}{@render selectAll(loose)}{/snippet}
					<Section
						title="Without a component"
						count={loose.length}
						help="When one of these fires, Firstline can't tell what it means for people. Say what each belongs to, or mute it."
						{actions}
					>
						<Table
							rows={loose.slice(0, limit)}
							key={(c) => c.id}
							label="Checks without a component"
							dimmed={(c) => c.muted}
							columns={[
								{ label: 'Check', cell: name, sort: (c) => c.name },
								{ label: 'State', cell: state, sort: (c) => c.state, narrow: 'label', class: beside },
								{ label: 'Since', cell: since, sort: (c) => c.stateSince, narrow: 'all' },
								{ label: 'Source', cell: source, sort: (c) => sourceName(c.sourceId), narrow: 'all' },
								admin && { label: 'Belongs to', cell: guess, narrow: 'label', class: beside }
							]}
						/>
					</Section>
				{:else if !filtering}
					<p class="flex items-center gap-2 text-ink-2">Every check belongs to a component.</p>
				{/if}

				{#if placed.length}
					{#snippet actions()}{@render selectAll(placed)}{/snippet}
					<Section title="With a component" count={placed.length} {actions}>
						<Table
							rows={placed.slice(0, limit)}
							key={(c) => c.id}
							label="Checks with a component"
							dimmed={(c) => c.muted}
							columns={[
								{ label: 'Check', cell: name, sort: (c) => c.name },
								{ label: 'State', cell: state, sort: (c) => c.state, narrow: 'label', class: beside },
								{ label: 'Since', cell: since, sort: (c) => c.stateSince, narrow: 'all' },
								{ label: 'Source', cell: source, sort: (c) => sourceName(c.sourceId), narrow: 'all' },
								{
									label: 'Component',
									cell: component,
									sort: (c) => names.component(c.componentId!),
									narrow: 'label',
									class: beside
								}
							]}
						/>
					</Section>
				{/if}

				{#if own.length}
					<Section
						title="Certificates, connections and app reports"
						count={own.length}
						help="Firstline makes these for its monitors and runners. When one fires, only you hear about it."
					>
						<Table
							rows={own.slice(0, limit)}
							key={(c) => c.id}
							label="Certificates, connections and app reports"
							dimmed={(c) => c.muted}
							columns={[
								{ label: 'Check', cell: name, sort: (c) => c.name },
								{ label: 'State', cell: state, sort: (c) => c.state, narrow: 'label', class: beside },
								{ label: 'Since', cell: since, sort: (c) => c.stateSince, narrow: 'all' },
								{ label: 'It said', cell: said, narrow: 'label', class: beside }
							]}
						/>
					</Section>
				{/if}
			</div>
			{#if Math.max(loose.length, placed.length, own.length) > limit}
				<Button class="mt-6" onclick={() => void (limit += PAGE)}>Show {PAGE} more</Button>
			{/if}
			{#if !shown.length}
				<Empty title="Nothing matches these filters">
					{#snippet actions()}<Button onclick={() => set({ search: '', state: '', source: '', component: '' })}>
							Clear the filters
						</Button>{/snippet}
				</Empty>
			{/if}
		{:else}
			<Empty title="No checks yet">
				A check is one thing a source watches: a website in Kuma, a job in Healthchecks, a disk in Netdata. They turn up here by
				themselves the first time their source reports on them.
				{#snippet actions()}
					<Button href={resolve('signals')}>Connect a source</Button>
					<Button href={resolve('signals/monitors')}>Add a monitor</Button>
				{/snippet}
			</Empty>
		{/if}
	{/snippet}
</Loadable>

{const openCheck = $derived(all.find((c) => c.id === opened))}
{#if openCheck}
	{#key openCheck.id}
		<CheckSheet check={openCheck} sources={sources.data ?? []} onclose={() => (opened = undefined)} onchange={reload} />
	{/key}
{/if}
{#if changing}
	<ChangeChecks
		bind:open={changing}
		checks={selected}
		likely={sameGuess}
		ondone={async () => {
			await reload();
			chosen.clear();
		}}
	/>
{/if}
