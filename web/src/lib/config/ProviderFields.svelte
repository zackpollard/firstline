<!-- The settings that a provider asks for, one field each, and who asks if it's a plugin. Put it in a `Form`. -->
<script lang="ts">
	import { inputFor } from '#lib/people/channels.ts';
	import { Checkbox, Field, Input, PasswordInput, Select } from '#lib/ui/index.ts';
	import { byline, type Provider, type ProviderField } from './catalog.ts';

	interface Props {
		fields: readonly ProviderField[];
		values: Record<string, string>;
		/** Whose fields they are. Leave it out where that's said already. */
		provider?: Provider;
	}
	let { fields, values = $bindable(), provider }: Props = $props();
	const by = $derived(byline(provider));
</script>

{#if by}<p class="text-sm text-ink-2">{by}. It gets what you enter here.</p>{/if}

{#each fields as field (field.name)}
	{#if field.type === 'boolean'}
		<Checkbox
			label={field.label}
			{...field.help && { help: field.help }}
			bind:checked={() => values[field.name] === 'true', (on) => (values[field.name] = String(on))}
		/>
	{:else}
		<Field name={field.name} label={field.label} optional={!field.required} {...field.help && { help: field.help }}>
			{#if field.type === 'select'}
				<Select
					bind:value={() => values[field.name] ?? '', (next) => (values[field.name] = next)}
					options={(field.options ?? []).map((value) => ({ value, label: value }))}
				/>
			{:else if field.type === 'secret'}
				<PasswordInput autocomplete="off" bind:value={() => values[field.name] ?? '', (next) => (values[field.name] = next)} />
			{:else}
				<Input
					type={inputFor(field).type as 'text'}
					mono={inputFor(field).mono}
					autocomplete={inputFor(field).autocomplete as 'off'}
					placeholder={field.type === 'phone' ? '+44 7700 900118' : undefined}
					bind:value={() => values[field.name] ?? '', (next) => (values[field.name] = String(next ?? ''))}
				/>
			{/if}
		</Field>
	{/if}
{/each}
