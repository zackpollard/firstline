<!-- Adds or edits a group of components, in a dialog. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type ComponentGroup } from '#lib/api/index.ts';
	import { lastPosition } from '#lib/config/order.ts';
	import { shared } from '#lib/data/index.ts';
	import { slugify } from '#lib/format.ts';
	import { Checkbox, Field, Form, form, Input, toast } from '#lib/ui/index.ts';

	let { group, ondone }: { group?: ComponentGroup | undefined; ondone: () => void } = $props();

	const start = untrack(() => ({ name: group?.name ?? '', slug: group?.slug ?? '', collapsed: group?.collapsed ?? false }));
	const it = form(start, async (values) => {
		const position = group?.position ?? lastPosition(shared.groups.data ?? []);
		const body = { ...values, position };
		if (group) await call(api.PUT('/api/v1/groups/{id}', { params: { path: { id: group.id } }, body }));
		else await call(api.POST('/api/v1/groups', { body }));
		toast.ok(group ? `${values.name} saved.` : `${values.name} added.`);
		await shared.groups.refresh();
	});
	let ownSlug = $state(untrack(() => !!group));
</script>

<Form of={it} submit={group ? 'Save changes' : 'Add group'} {ondone} oncancel={ondone}>
	<Field name="name" label="Name" help="Shown as a heading on the status page.">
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
	<Field name="slug" label="Short name" help="Config files refer to it by this name.">
		<Input mono bind:value={it.values.slug} oninput={() => (ownSlug = true)} />
	</Field>
	<Checkbox
		bind:checked={it.values.collapsed}
		label="Start folded on the status page"
		help="It opens by itself when something in it isn't working."
	/>
</Form>
