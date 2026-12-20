<script lang="ts">
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { resolve } from '$app/paths';
	import { api, call, type Component, type ComponentGroup } from '#lib/api/index.ts';
	import Chips from '#lib/config/Chips.svelte';
	import { moved } from '#lib/config/order.ts';
	import { percentText, uptimeSummary } from '#lib/config/uptime.ts';
	import UptimeBars from '#lib/config/UptimeBars.svelte';
	import { resource, shared } from '#lib/data/index.ts';
	import { dotted, plural } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		confirm,
		Dialog,
		Empty,
		Loadable,
		Managed,
		Menu,
		PageTitle,
		SearchInput,
		Section,
		Sheet,
		Status,
		Time,
		type MenuItem
	} from '#lib/ui/index.ts';
	import { words } from '#lib/words.ts';
	import ComponentForm from '../ComponentForm.svelte';
	import GroupForm from '../GroupForm.svelte';
	import { cantMove, moveItems, removeComponent } from '../actions.ts';

	const uptime = resource((signal) => call(api.GET('/api/v1/uptime', { params: { query: { days: 90 } }, signal })), {
		on: ['component.status', 'components.changed'],
		every: 30_000
	});

	let search = $state('');
	let status = $state<'' | Component['status']>('');
	let editing = $state.raw<Component>();
	let editingGroup = $state.raw<ComponentGroup>();

	const all = $derived(shared.components.data ?? []);
	const groups = $derived(shared.groups.data ?? []);
	const filtering = $derived(!!search || !!status);
	const shown = $derived(
		all.filter(
			(c) =>
				(!status || c.status === status) &&
				`${c.name} ${c.description} ${c.slug}`.toLowerCase().includes(search.trim().toLowerCase())
		)
	);
	const sections = $derived([
		...groups.map((group) => ({ group, list: shown.filter((c) => c.groupId === group.id) })),
		{ group: undefined, list: shown.filter((c) => !groups.some((g) => g.id === c.groupId)) }
	]);
	const statuses = $derived([
		{ value: '' as const, label: 'All', count: all.length },
		...(['outage', 'degraded', 'maintenance', 'operational'] as const).map((value) => ({
			value,
			label: words.componentStatus[value].label,
			count: all.filter((c) => c.status === value).length,
			mark: words.componentStatus[value]
		}))
	]);

	const uptimeOf = $derived(new Map(uptime.data?.map((u) => [u.componentId, u])));

	async function moveGroup(group: ComponentGroup, by: -1 | 1) {
		for (const { item, position } of moved(groups, group.id, by)) {
			const { name, slug, collapsed } = item;
			await call(
				api.PUT('/api/v1/groups/{id}', { params: { path: { id: item.id } }, body: { name, slug, collapsed, position } })
			);
		}
		await shared.groups.refresh();
	}

	const componentMenu = (component: Component): (MenuItem | 'line')[] => {
		const managed = component.managed && 'It comes from your config files';
		return [
			{ label: 'Edit', icon: Pencil, blocked: managed, run: () => (editing = component) },
			...moveItems(component),
			'line',
			{ label: 'Delete', icon: Trash2, danger: true, blocked: managed, run: () => removeComponent(component) }
		];
	};
	const groupMenu = (group: ComponentGroup): (MenuItem | 'line')[] => {
		const managed = group.managed && 'It comes from your config files';
		const inside = all.filter((c) => c.groupId === group.id).length;
		return [
			{ label: 'Edit', icon: Pencil, blocked: managed, run: () => (editingGroup = group) },
			{ label: 'Move up', icon: ArrowUp, blocked: cantMove(groups, group, -1), run: () => moveGroup(group, -1) },
			{ label: 'Move down', icon: ArrowDown, blocked: cantMove(groups, group, 1), run: () => moveGroup(group, 1) },
			'line',
			{
				label: 'Delete',
				icon: Trash2,
				danger: true,
				blocked: managed,
				run: () =>
					confirm({
						title: `Delete the group ${group.name}?`,
						body: inside
							? `Its ${plural(inside, 'component')} and their history stay, without a group.`
							: 'It has no components, so nothing else changes.',
						action: 'Delete group',
						danger: true,
						run: async () => {
							await call(api.DELETE('/api/v1/groups/{id}', { params: { path: { id: group.id } } }));
							await Promise.all([shared.groups.refresh(), shared.components.refresh()]);
						}
					})
			}
		];
	};
</script>

<PageTitle title="Components" />

{#snippet row(component: Component)}
	{const up = $derived(uptimeOf.get(component.id))}
	<li
		class="relative grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-2 border-b border-line py-3 hover:bg-hover/60 @4xl:grid-cols-[minmax(0,15rem)_minmax(0,1fr)_4.5rem_9.5rem_auto] @4xl:gap-x-6 @4xl:py-2.5"
	>
		<div class="min-w-0 @max-4xl:self-start">
			<a
				href={resolve(`components/${component.id}`)}
				class="font-semibold after:absolute after:inset-0 focus-visible:outline-none focus-visible:after:outline-3 focus-visible:after:outline-call"
			>
				{component.name}
			</a>
			<p class="text-sm text-ink-2">
				{dotted([component.critical && 'Critical', !component.public && 'Internal', component.description])}
			</p>
		</div>
		<div
			class="@max-4xl:order-3 @max-4xl:col-span-full @max-4xl:grid @max-4xl:grid-cols-[minmax(0,1fr)_auto] @max-4xl:items-end @max-4xl:gap-4"
		>
			{#if up}<UptimeBars days={up.days} label={uptimeSummary(up)} class="h-5 @max-4xl:h-4.5" />{:else}<div
					class="h-5"
				></div>{/if}
			<span class="figures text-sm leading-none text-ink-2 @4xl:hidden">{up ? percentText(up.percent) : ''}</span>
		</div>
		<span class="figures text-right @max-4xl:hidden">{up ? percentText(up.percent) : ''}</span>
		<div class="@max-4xl:text-right">
			<Status group="componentStatus" value={component.status} />
			<p class="text-sm text-ink-2">
				{#if component.overrideStatus}pinned by hand{:else}<Time at={component.statusSince} as="lasting" />{/if}
			</p>
		</div>
		{#if session.can('admin')}
			<!-- On narrow screens the same things are in the menu of the component's own page. -->
			<div class="relative z-1 @max-4xl:hidden">
				<Menu label="More for {component.name}" items={componentMenu(component)} />
			</div>
		{/if}
	</li>
{/snippet}

<Loadable from={shared.components} rows={10}>
	{#snippet children()}
		{#if all.length}
			<div class="mb-7 flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
				<Chips bind:value={status} label="Filter by status" options={statuses} />
				<SearchInput bind:value={search} label="Find a component" pause={0} class="w-full md:w-60" />
			</div>
			<div class="space-y-10">
				{#each sections as { group, list } (group?.id ?? '')}
					{#if list.length || (group && !filtering)}
						{#snippet actions()}
							{#if group?.managed}<Managed />{/if}
							{#if group && session.can('admin')}<Menu label="More for the group {group.name}" items={groupMenu(group)} />{/if}
						{/snippet}
						<Section title={group?.name ?? 'Not in a group'} count={list.length || undefined} {actions}>
							{#if list.length}
								<ul class="@container border-t border-line">
									{#each list as component (component.id)}{@render row(component)}{/each}
								</ul>
							{:else}
								<p class="border-t border-line py-3 text-ink-2">
									Nothing in it yet, so the status page leaves it out. Choose it when you add or edit a component.
								</p>
							{/if}
						</Section>
					{/if}
				{/each}
			</div>
			{#if !shown.length}
				<Empty title="Nothing matches">
					{#if status}No component is {words.componentStatus[status].label.toLowerCase()}{search
							? ` and called “${search}”`
							: ''}.
					{:else}No component is called “{search}”.{/if}
				</Empty>
			{/if}
		{:else}
			<Empty title="No components yet">
				Add what people use, such as Photos or Mail, and the hosts it runs on. Then say which checks belong to it, and its status
				follows by itself.
			</Empty>
		{/if}
	{/snippet}
</Loadable>

<Sheet bind:open={() => !!editing, (open) => !open && (editing = undefined)} title="Edit {editing?.name ?? ''}">
	{#if editing}
		<ComponentForm component={editing} ondone={() => (editing = undefined)} oncancel={() => (editing = undefined)} />
	{/if}
</Sheet>
<Dialog bind:open={() => !!editingGroup, (open) => !open && (editingGroup = undefined)} title="Edit {editingGroup?.name ?? ''}">
	{#if editingGroup}<GroupForm group={editingGroup} ondone={() => (editingGroup = undefined)} />{/if}
</Dialog>
