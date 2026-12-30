<!--
  A label, help and error around one control. `name` is the field's path in the request body; in a
  `Form` the server's error for that path shows up here. Any control from the kit inside is wired up.
-->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import { currentForm, provideField } from './form.svelte.ts';
	import Glyph from './Glyph.svelte';

	interface Props {
		label: string;
		name?: string;
		help?: string | Snippet;
		/** Overrides the form's error for `name`. */
		error?: string | undefined;
		/** Marks the few that may stay empty. Everything else is expected. */
		optional?: boolean;
		/** For groups such as `Choice` and `TagInput`, which label themselves. */
		group?: boolean;
		class?: string;
		children: Snippet;
	}
	let { label, name, help, error, optional = false, group = false, class: classes = '', children }: Props = $props();

	const id = $props.id();
	const form = currentForm();
	const problem = $derived(error ?? (name ? form?.problem(name) : undefined));
	const describedBy = $derived([help && `${id}-help`, problem && `${id}-error`].filter(Boolean).join(' ') || undefined);

	$effect(() => {
		if (!name || !form) return;
		const field = name;
		form.shown.add(field);
		return () => form.shown.delete(field);
	});

	provideField({
		get attributes() {
			return {
				id,
				'aria-describedby': describedBy,
				'aria-invalid': problem ? (true as const) : undefined,
				'aria-required': optional ? undefined : (true as const)
			};
		}
	});
</script>

{#snippet labelText()}
	{label}{#if optional}<span class="font-normal text-ink-3">{' '}(optional)</span>{/if}
{/snippet}

{#snippet rest()}
	{@render children()}
	{#if problem}
		<p id="{id}-error" class="mt-1.5 flex items-start gap-1.5 text-sm font-medium text-bad-text">
			<Glyph shape="stop" class="mt-[0.2em]" />{problem}
		</p>
	{/if}
	{#if help}
		<div id="{id}-help" class="mt-1.5 max-w-prose text-sm text-ink-2">
			{#if typeof help === 'string'}{help}{:else}{@render help()}{/if}
		</div>
	{/if}
{/snippet}

{#if group}
	<fieldset class={['min-w-0', classes]} aria-describedby={describedBy} data-invalid={problem ? true : undefined}>
		<legend class="mb-1.5 font-semibold">{@render labelText()}</legend>
		{@render rest()}
	</fieldset>
{:else}
	<div class={['min-w-0', classes]}>
		<label for={id} class="mb-1.5 block font-semibold">{@render labelText()}</label>
		{@render rest()}
	</div>
{/if}
