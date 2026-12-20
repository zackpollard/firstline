<script lang="ts">
	import type { Snippet } from 'svelte';
	import type { HTMLInputAttributes } from 'svelte/elements';

	interface Props extends Omit<HTMLInputAttributes, 'class' | 'type' | 'checked'> {
		checked?: boolean;
		label: string;
		help?: string;
		/** Hides the label but keeps it for screen readers, for rows of a table. */
		bare?: boolean;
		class?: string;
		children?: Snippet;
	}
	let { checked = $bindable(false), label, help, bare = false, class: classes = '', children, ...rest }: Props = $props();
	const id = $props.id();
</script>

<div class={['flex items-start gap-2.5', classes]}>
	<input
		{...rest}
		{id}
		type="checkbox"
		bind:checked
		aria-label={bare ? label : undefined}
		aria-describedby={help ? `${id}-help` : undefined}
		class="mt-[0.2em] size-[1.15rem] shrink-0 accent-ink"
	/>
	{#if !bare}
		<div class="min-w-0">
			<label for={id}>{label}</label>
			{#if help}<p id="{id}-help" class="text-sm text-ink-2">{help}</p>{/if}
			{@render children?.()}
		</div>
	{/if}
</div>
