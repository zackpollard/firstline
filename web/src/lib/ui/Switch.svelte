<!--
  An on/off setting, with its label on the left. Inside a form it's a plain value. Outside one, pass
  `onchange` to save at once; if that fails the switch goes back and a toast says why.
-->
<script lang="ts">
	import { tick } from 'svelte';
	import { session, type Role } from '#lib/session.svelte.ts';
	import { focusIfLost } from './focus.ts';
	import { toast } from './toast.svelte.ts';

	interface Props {
		checked?: boolean;
		label: string;
		help?: string;
		/** Hides the label but keeps it for screen readers, for rows of a table. */
		bare?: boolean;
		disabled?: boolean;
		needs?: Role;
		onchange?: (checked: boolean) => Promise<unknown>;
		class?: string;
	}
	let {
		checked = $bindable(false),
		label,
		help,
		bare = false,
		disabled = false,
		needs,
		onchange,
		class: classes = ''
	}: Props = $props();
	const id = $props.id();
	let saving = $state(false);
	let element = $state<HTMLInputElement>();
	const off = $derived(disabled || saving || (needs !== undefined && !session.can(needs)));

	async function changed() {
		if (!onchange) return;
		saving = true;
		try {
			await onchange(checked);
		} catch (error) {
			checked = !checked;
			toast.error(error);
		} finally {
			saving = false;
			// It can't have the focus while it's disabled, and the next press belongs to it.
			await tick();
			focusIfLost(() => element);
		}
	}
</script>

<div class={['flex items-start justify-between gap-6', classes]}>
	{#if !bare}
		<div class="min-w-0">
			<label for={id} class="font-semibold">{label}</label>
			{#if help}<p id="{id}-help" class="max-w-prose text-sm text-ink-2">{help}</p>{/if}
		</div>
	{/if}
	<input
		{id}
		bind:this={element}
		type="checkbox"
		role="switch"
		bind:checked
		onchange={changed}
		disabled={off}
		aria-label={bare ? label : undefined}
		aria-describedby={help && !bare ? `${id}-help` : undefined}
		class="relative mt-0.5 h-6 w-11 shrink-0 cursor-pointer appearance-none rounded-full border-2 border-line-strong bg-sunken transition-colors
			before:absolute before:top-1/2 before:left-[3px] before:size-3.5 before:-translate-y-1/2 before:rounded-full before:bg-line-strong before:transition-[translate,background-color]
			checked:border-ink checked:bg-ink checked:before:translate-x-5 checked:before:bg-ground disabled:cursor-not-allowed disabled:opacity-50"
	/>
</div>
