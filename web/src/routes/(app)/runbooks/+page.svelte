<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import { resolve } from '$app/paths';
	import type { Runbook } from '#lib/api/index.ts';
	import ComponentLine from '#lib/config/ComponentLine.svelte';
	import { loadChecks, loadRunbooks } from '#lib/config/load.ts';
	import { excerpt, runbookReach, uncovered } from '#lib/config/runbooks.ts';
	import { shared } from '#lib/data/index.ts';
	import FromPlugin from '#lib/parts/FromPlugin.svelte';
	import { plural } from '#lib/format.ts';
	import { Button, Empty, Loadable, Managed, PageHeader, SearchInput, Section, Table, Time } from '#lib/ui/index.ts';

	const runbooks = loadRunbooks();
	const checks = loadChecks();

	let search = $state('');
	const components = $derived(shared.components.data ?? []);
	const all = $derived(runbooks.data ?? []);
	const shown = $derived(
		all.filter((r) => `${r.title} ${r.body} ${r.components.join(' ')}`.toLowerCase().includes(search.trim().toLowerCase()))
	);
	const missing = $derived(checks.data && shared.components.data ? uncovered(all, components, checks.data) : []);
	let everything = $state(false);
	const SHOWN = 6;
</script>

{#snippet title(runbook: Runbook)}
	<a href={resolve(`runbooks/${runbook.id}`)} class="link font-semibold">
		{runbook.title}
	</a>
	{#if runbook.managed}<Managed />{/if}
	{#if runbook.draft}<span class="rounded-sm bg-sunken px-1.5 py-0.5 text-sm font-normal text-ink-2">Draft</span>{/if}
	<FromPlugin from={runbook} />
	<span class="block max-w-prose text-sm font-normal text-ink-2">{excerpt(runbook.body)}</span>
{/snippet}
{#snippet about(runbook: Runbook)}
	{const reach = $derived(runbookReach(runbook, components, checks.data ?? []))}
	{#if reach.components.length}
		<span class="flex flex-wrap gap-x-4 gap-y-1">
			{#each reach.components as component (component.id)}<ComponentLine {component} />{/each}
		</span>
	{/if}
	{#if runbook.checks.length}
		<span class="block text-sm text-ink-2">
			{#each runbook.checks as pattern, i (pattern)}{i ? ', ' : ''}<span class="font-mono">
					{pattern}
				</span>{/each}{#if checks.data}, now {plural(reach.checks.length, 'check')}{/if}
		</span>
	{/if}
	{#if !runbook.components.length && !runbook.checks.length}<span class="text-ink-2">Nothing yet</span>{/if}
{/snippet}
{#snippet changed(runbook: Runbook)}<Time at={runbook.updatedAt} />{/snippet}
{#snippet actions()}
	<Button look="primary" icon={Plus} needs="responder" href={resolve('runbooks/new')}>Write a runbook</Button>
{/snippet}

<PageHeader
	title="Runbooks"
	lede="These are your instructions. Open a component to see the responder’s own experience."
	{actions}
/>

<Loadable from={runbooks}>
	{#snippet children()}
		{#if all.length}
			{#if all.length > 5}<SearchInput bind:value={search} label="Find a runbook" pause={0} class="mb-5 max-w-sm" />{/if}
			{#if shown.length}
				<Table
					rows={shown}
					key={(r) => r.id}
					label="Runbooks"
					columns={[
						{ label: 'Title', cell: title, sort: (r) => r.title },
						{ label: 'Goes with', cell: about },
						{ label: 'Changed', cell: changed, sort: (r) => r.updatedAt }
					]}
				/>
			{:else}<Empty title="No runbook has “{search}” in it" />{/if}
		{:else}
			<Empty title="No runbooks yet">
				Write down what you'd tell a colleague who has to fix this at night: where it runs, what usually helps, and what to leave
				alone. The responder reads it before it does anything.
			</Empty>
		{/if}

		{#if missing.length && !search}
			<Section
				title="Without a runbook"
				count={missing.length}
				help="When one of these breaks, the responder starts from nothing."
				class="mt-10"
			>
				<ul class="border-t border-line">
					{#each everything ? missing : missing.slice(0, SHOWN) as component (component.id)}
						<li class="flex items-center justify-between gap-4 border-b border-line py-2">
							<span>
								<ComponentLine {component} />
								{#if component.critical}<span class="ml-2 text-sm text-ink-2">Critical</span>{/if}
							</span>
							<Button size="small" needs="responder" href="{resolve('runbooks/new')}?component={component.slug}">
								Write one<span class="sr-only"> for {component.name}</span>
							</Button>
						</li>
					{/each}
				</ul>
				{#if !everything && missing.length > SHOWN}
					<Button class="mt-4" onclick={() => void (everything = true)}>Show all {missing.length}</Button>
				{/if}
			</Section>
		{/if}
	{/snippet}
</Loadable>
