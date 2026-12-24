<!-- Connects a secret store, or changes one. The catalog says what each kind asks for and how to set it up. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import type { SecretStore } from '#lib/api/index.ts';
	import { choices, providerOf, providers } from '#lib/config/catalog.ts';
	import ProviderFields from '#lib/config/ProviderFields.svelte';
	import Steps from '#lib/config/Steps.svelte';
	import { channelConfig, startValues } from '#lib/people/channels.ts';
	import { Choice, Field, Form, form, Input, Markdown, Switch } from '#lib/ui/index.ts';

	interface Props {
		/** The store to change. Without one it's a new one. */
		row: SecretStore | undefined;
		save: (store: SecretStore) => Promise<void>;
	}
	let { row, save }: Props = $props();

	const initial = untrack(() => row);
	const start = (kind: string) => startValues(providerOf('stores', kind)!);
	const first = initial?.kind ?? providers('stores')[0]!.kind;
	const draft = form(
		{
			name: initial?.name ?? '',
			kind: first,
			config: { ...start(first), ...initial?.config },
			askForKeys: initial?.askForKeys ?? false
		},
		({ config, ...store }) => save({ ...store, config: channelConfig(providerOf('stores', store.kind)!, config) })
	);
	const provider = $derived(providerOf('stores', draft.values.kind)!);
	const guide = $derived(initial ? undefined : provider.display.guide);
</script>

<Form of={draft} submit="Save store">
	{#if !initial}
		<Field group label="Kind">
			<Choice
				bind:value={() => draft.values.kind, (kind) => ((draft.values.kind = kind!), (draft.values.config = start(kind!)))}
				options={choices('stores')}
			/>
		</Field>
	{/if}
	{#if guide}<section aria-label="Steps"><Steps steps={guide.steps} /></section>{/if}
	<Field name="name" label="Name" help="What secrets refer to it by, such as keys.">
		<Input bind:value={draft.values.name} />
	</Field>
	<ProviderFields fields={provider.fields} bind:values={draft.values.config} />
	{#if guide}
		<Markdown text={guide.test.say} />
		{#each guide.notes ?? [] as note, i (i)}<Markdown text={note.say} />{/each}
	{:else if provider.fields.some((f) => f.type === 'secret')}
		<p class="text-ink-2">Leave the login blank to keep it. A new address needs it again.</p>
	{/if}
	<Switch
		label="The responder may ask for any key in here, one use at a time"
		help="During an incident it can search the names of all keys that this login sees, never their values, and an admin has to approve each script that gets one."
		bind:checked={draft.values.askForKeys}
	/>
</Form>
