<!-- Adds or edits a component, in a sheet. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type Component } from '#lib/api/index.ts';
	import { lastPosition } from '#lib/config/order.ts';
	import { reach } from '#lib/config/graph.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { listed, slugify } from '#lib/format.ts';
	import { componentBody } from './actions.ts';
	import { Checkbox, Field, Form, form, Input, Picker, Select, Textarea, toast } from '#lib/ui/index.ts';

	interface Props {
		component?: Component | undefined;
		/** The group a new one starts in. */
		groupId?: string | null;
		ondone: (saved: Component) => void;
		oncancel: () => void;
	}
	let { component, groupId = null, ondone, oncancel }: Props = $props();

	const all = $derived(shared.components.data ?? []);
	const start = untrack(() => ({
		name: component?.name ?? '',
		slug: component?.slug ?? '',
		description: component?.description ?? '',
		groupId: component ? component.groupId : groupId,
		runnerId: component?.runnerId ?? null,
		escalationPolicyId: component?.escalationPolicyId ?? null,
		dependsOn: component?.dependsOn ?? [],
		public: component?.public ?? true,
		critical: component?.critical ?? false,
		alwaysPage: component?.alwaysPage ?? false
	}));

	const at = (id: string) => ({ params: { path: { id } } });
	let saved: Component | undefined;
	const it = form(start, async (values, changed) => {
		const { groupId } = changed;
		// The rest goes back as it is by now, and not as it was when this was opened.
		const now = component && (await call(api.GET('/api/v1/components/{id}', at(component.id)))).component;
		const position = now && groupId === undefined ? now.position : lastPosition(all.filter((c) => c.groupId === values.groupId));
		const body = componentBody({ ...(now ? { ...now, ...changed } : values), position });
		saved = component
			? await call(api.PUT('/api/v1/components/{id}', { ...at(component.id), body }))
			: await call(api.POST('/api/v1/components', { body }));
		toast.ok(component ? `${saved.name} saved.` : `${saved.name} added.`);
		await shared.components.refresh();
	});

	// A new component's short name follows its name until someone types their own.
	let ownSlug = $state(untrack(() => !!component));

	// Anything that already needs this one can't also be needed by it.
	const dependents = $derived(component ? reach(all, component.id, 'breaks') : []);
	const candidates = $derived(all.filter((c) => c.id !== component?.id && !dependents.includes(c)));
	const groups = $derived([
		{ value: null, label: 'No group' },
		...(shared.groups.data ?? []).map((g) => ({ value: g.id, label: g.name }))
	]);
	const oncall = resource((signal) => call(api.GET('/api/v1/oncall', { signal })), { on: ['settings.changed'] });
	const policies = $derived.by(() => {
		const list = oncall.data?.policies ?? [];
		const usual = list.find((p) => p.isDefault);
		const chosen = start.escalationPolicyId;
		return [
			{ value: null, label: usual ? `The default, ${usual.name}` : 'The default' },
			...list.map((p) => ({
				value: p.id as string | null,
				label: p.isDefault ? `${p.name}, also if the default changes` : p.name
			})),
			// Until the list is here, or if it doesn't load, the one it has must not look like the default.
			...(chosen && !list.some((p) => p.id === chosen) ? [{ value: chosen, label: 'The one it has now' }] : [])
		];
	});
	const groupName = (id: string | null) => shared.groups.data?.find((g) => g.id === id)?.name ?? 'No group';
</script>

<Form of={it} submit={component ? 'Save changes' : 'Add component'} ondone={() => saved && ondone(saved)} {oncancel}>
	<Field name="name" label="Name" help="What people call it: Photos, not photos-web-1.">
		<Input
			bind:value={
				() => it.values.name,
				(next) => {
					it.values.name = String(next ?? '');
					if (!ownSlug) it.values.slug = slugify(it.values.name);
				}
			}
		/>
	</Field>
	<Field
		name="slug"
		label="Short name"
		help={component
			? 'Runbooks and recorded changes refer to it by this name. If you change it here, change it there too.'
			: 'Runbooks, config files and recorded changes refer to it by this name.'}
	>
		<Input mono bind:value={it.values.slug} oninput={() => (ownSlug = true)} />
	</Field>
	<Field name="description" label="Description" optional help="One line for the status page.">
		<Textarea rows={2} bind:value={it.values.description} />
	</Field>
	<Field name="groupId" label="Group"><Select bind:value={it.values.groupId} options={groups} /></Field>

	<Field name="dependsOn" label="Needs" optional>
		{#snippet help()}
			What has to work for this to work, such as its host or its database. When one of those goes down, this joins the same
			incident.
			{#if dependents.length}
				{listed(dependents.map((c) => c.name))}
				{dependents.length === 1 ? "isn't" : "aren't"} offered, because {dependents.length === 1 ? 'it needs' : 'they need'} this.
			{/if}
		{/snippet}
		<Picker
			multiple
			bind:value={it.values.dependsOn}
			options={candidates.map((c) => ({ value: c.id, label: c.name, help: groupName(c.groupId) }))}
		/>
	</Field>
	<Field name="runnerId" label="Host" optional help="The runner on the machine it lives on. The responder looks there first.">
		<Picker
			bind:value={it.values.runnerId}
			options={(shared.runners.data ?? [])
				.filter((r) => !r.revokedAt)
				.map((r) => ({ value: r.id, label: r.name, help: r.online ? 'Connected' : 'Offline' }))}
		/>
	</Field>

	<fieldset class="space-y-3.5 border-t border-line pt-5">
		<legend class="sr-only">How it counts</legend>
		<Checkbox
			bind:checked={it.values.public}
			label="Show it on the status page"
			help="Leave this off for hosts and databases. Their names then never appear in public."
		/>
		<Checkbox
			bind:checked={it.values.critical}
			label="Critical"
			help="When it's down the incident is critical, whatever else is affected."
		/>
		<Checkbox
			bind:checked={it.values.alwaysPage}
			label="Page at any hour"
			help="Pages about it don't wait for anyone's working hours."
		/>
	</fieldset>
	<Field
		name="escalationPolicyId"
		label="Who is paged about it"
		help="The escalation policy for incidents it's most likely the cause of."
	>
		<Select bind:value={it.values.escalationPolicyId} options={policies} />
	</Field>
</Form>
