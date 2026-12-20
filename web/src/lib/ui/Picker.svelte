<!--
  Picks from a long list by typing: components, people, checks. With `multiple`, the choices show
  below as removable tags. For fewer than about ten options, `Select` or `Choice` is easier to use.
-->
<script lang="ts">
	import Check from '@lucide/svelte/icons/check';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import { Combobox } from 'bits-ui';
	import { controlStyle, currentField } from './form.svelte.ts';
	import Tags from './Tags.svelte';

	interface Option {
		value: string;
		label: string;
		/** A second line, such as the group or the source. */
		help?: string;
	}
	type Props = {
		options: readonly Option[];
		/** For a picker outside a `Field`. */
		label?: string;
		placeholder?: string;
	} & ({ multiple: true; value: string[] } | { multiple?: false; value: string | null | undefined });
	let { options, label, placeholder = 'Type to search', multiple = false, value = $bindable() }: Props = $props();

	const field = currentField();
	let typed = $state('');
	let open = $state(false);

	const found = $derived.by(() => {
		const wanted = typed.trim().toLowerCase();
		return wanted ? options.filter((o) => `${o.label} ${o.help ?? ''}`.toLowerCase().includes(wanted)) : options;
	});
	const labelOf = (id: string) => options.find((o) => o.value === id)?.label ?? id;
	const chosen = $derived(Array.isArray(value) ? value : []);
</script>

{#snippet body()}
	<div class="relative">
		<Combobox.Input
			{...field?.attributes}
			aria-label={label}
			{placeholder}
			autocomplete="off"
			oninput={(event) => {
				typed = event.currentTarget.value;
				open = true; // Pasting and dictating press no key, which is all the combobox listens for.
			}}
			onclick={() => (open = true)}
			class="{controlStyle} pr-9"
		/>
		<Combobox.Trigger aria-label="Show all" class="absolute inset-y-0 right-0 grid w-9 place-items-center text-ink-2">
			<ChevronDown class="size-4" />
		</Combobox.Trigger>
	</div>
	<Combobox.Portal>
		<Combobox.Content
			sideOffset={4}
			class="z-50 max-h-[min(20rem,var(--bits-combobox-content-available-height))] w-(--bits-combobox-anchor-width) overflow-y-auto rounded-md bg-surface py-1 shadow-over"
		>
			{#each found as option (option.value)}
				<Combobox.Item
					value={option.value}
					label={option.label}
					class="flex items-start gap-2.5 px-3 py-2 outline-none data-highlighted:bg-hover pointer-coarse:py-3"
				>
					{#snippet children({ selected })}
						<Check class="mt-1 size-4 shrink-0 {selected ? '' : 'invisible'}" />
						<span class="min-w-0">
							<span class="block">{option.label}</span>{#if option.help}<span class="block text-sm text-ink-2">
									{option.help}
								</span>{/if}
						</span>
					{/snippet}
				</Combobox.Item>
			{:else}
				<p class="px-3 py-2 text-ink-2">Nothing matches “{typed}”.</p>
			{/each}
		</Combobox.Content>
	</Combobox.Portal>
{/snippet}

{#if multiple}
	<Combobox.Root
		type="multiple"
		bind:open
		inputValue={open ? undefined : ''}
		bind:value={() => chosen, (next) => (value = next)}
		onOpenChangeComplete={(nowOpen) => {
			if (!nowOpen) typed = '';
		}}
	>
		{@render body()}
	</Combobox.Root>
	<Tags
		items={chosen.map((id) => ({ value: id, label: labelOf(id) }))}
		onremove={(id) => (value = chosen.filter((v) => v !== id))}
	/>
{:else}
	<Combobox.Root
		type="single"
		bind:open
		allowDeselect
		inputValue={open ? undefined : typeof value === 'string' && value ? labelOf(value) : ''}
		bind:value={() => (typeof value === 'string' ? value : ''), (next) => (value = next || null)}
		onOpenChangeComplete={(nowOpen) => {
			if (!nowOpen) typed = '';
		}}
	>
		{@render body()}
	</Combobox.Root>
{/if}
