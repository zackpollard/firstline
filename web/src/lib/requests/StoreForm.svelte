<!-- Connects a secret store, or changes one. The catalog says what each kind asks for and how to set it up. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import type { Catalog, SecretStore } from '#lib/api/index.ts';
	import { choices, isCurrent, providerOf, providers } from '#lib/config/catalog.ts';
	import ProviderFields from '#lib/config/ProviderFields.svelte';
	import Steps from '#lib/config/Steps.svelte';
	import { channelConfig, startValues } from '#lib/people/channels.ts';
	import { Choice, Field, Form, form, Input, Markdown, Notice, Switch } from '#lib/ui/index.ts';

	interface Props {
		/** The store to change. Without one it's a new one. */
		row: SecretStore | undefined;
		/** Which plugins the settings are from that this changes. */
		installed: Catalog['installed'];
		save: (store: SecretStore) => Promise<void>;
	}
	let { row, installed, save }: Props = $props();

	const initial = untrack(() => row);
	/** The kind as it was when it was chosen. If its plugin goes meanwhile, the server says so when this is saved. */
	let provider = $state.raw(untrack(() => providerOf('stores', initial?.kind ?? providers('stores')[0]!.kind)!));
	const draft = form(
		untrack(() => ({
			name: initial?.name ?? '',
			config: { ...startValues(provider), ...initial?.config },
			askForKeys: initial?.askForKeys ?? false
		})),
		({ config, ...store }) => save({ ...store, kind: provider.kind, config: channelConfig(provider, config) })
	);
	/** The server takes the settings only for the plugins they're from. So what's shown here has to be of the same one. */
	const other = $derived(!isCurrent(provider, installed));
	function choose(kind: string) {
		provider = providerOf('stores', kind)!;
		draft.values.config = startValues(provider);
	}
	const guide = $derived(initial ? undefined : provider.display.guide);
</script>

<Form of={draft} submit="Save store" blocked={other && 'The plugin changed'}>
	{#if other}
		<Notice tone="warn" title="Its plugin changed just now">
			What you see here is from before that. Close this and open it again, so that you know who gets the login.
		</Notice>
	{/if}
	{#if !initial}
		<Field group label="Kind">
			<Choice bind:value={() => provider.kind, (kind) => choose(kind!)} options={choices('stores')} />
		</Field>
	{/if}
	{#if guide}<section aria-label="Steps"><Steps steps={guide.steps} /></section>{/if}
	<Field name="name" label="Name" help="What secrets refer to it by, such as keys.">
		<Input bind:value={draft.values.name} />
	</Field>
	<ProviderFields {provider} fields={provider.fields} bind:values={draft.values.config} />
	{#if guide}
		<Markdown text={guide.test.say} />
		{#each guide.notes ?? [] as note, i (i)}<Markdown text={note.say} />{/each}
	{:else if initial && provider.fields.some((f) => f.type === 'secret')}
		<p class="text-ink-2">Leave the login blank to keep it. A new address needs it again.</p>
	{/if}
	<Switch
		label="The responder may ask for any key in here, one use at a time"
		help="During an incident it can search the names of all keys that this login sees, never their values, and an admin has to approve each script that gets one."
		bind:checked={draft.values.askForKeys}
	/>
</Form>
