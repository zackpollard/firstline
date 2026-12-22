<!-- Connects a new source, or changes one. What to do in the other tool comes after this. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type CreatedSource, type Source } from '#lib/api/index.ts';
	import { can, providerOf } from '#lib/config/catalog.ts';
	import { sourceKinds, usualName, type SourceKind } from '#lib/config/setup.ts';
	import { mappingConfig, mappingOf } from '#lib/config/webhook.ts';
	import { Choice, Field, Form, form, Input, toast } from '#lib/ui/index.ts';
	import MappingFields from './MappingFields.svelte';

	interface Props {
		source?: Source | undefined;
		oncreated?: (made: CreatedSource) => void;
		onsaved?: () => void;
		oncancel: () => void;
	}
	let { source, oncreated, onsaved, oncancel }: Props = $props();

	const kind = untrack(() => (source?.kind ?? sourceKinds[0]!.value) as SourceKind);
	const start = untrack(() => ({ kind, name: source?.name ?? usualName(kind), mapping: mappingOf(source?.config) }));
	let made: CreatedSource | undefined;

	const it = form(start, async ({ kind, name, mapping }) => {
		const config = can(providerOf('sources', kind), 'mapping') ? { config: mappingConfig(mapping) } : {};
		if (source) {
			await call(api.PATCH('/api/v1/sources/{id}', { params: { path: { id: source.id } }, body: { name, ...config } }));
			toast.ok(`${name} saved.`);
		} else made = await call(api.POST('/api/v1/sources', { body: { kind, name, ...config } }));
	});
	const provider = $derived(providerOf('sources', it.values.kind));
	let ownName = $state(untrack(() => !!source));
</script>

<Form of={it} submit={source ? 'Save changes' : 'Connect it'} ondone={() => (made ? oncreated?.(made) : onsaved?.())} {oncancel}>
	{#if !source}
		<Field name="kind" label="What sends the alerts?" group>
			<Choice
				bind:value={it.values.kind}
				options={sourceKinds}
				onchange={(next) => {
					if (!ownName) it.values.name = usualName(next);
				}}
			/>
		</Field>
	{/if}
	<Field name="name" label="Name" help={provider?.display.nameHelp ?? 'To tell it from others of its kind.'}>
		<Input bind:value={it.values.name} oninput={() => (ownName = true)} />
	</Field>
	{#if can(provider, 'mapping')}<MappingFields bind:value={it.values.mapping} error={it.errors['config']} />{/if}
</Form>
