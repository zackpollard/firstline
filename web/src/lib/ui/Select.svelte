<!-- The browser's own select: phones show it best, and it works with every assistive technology. -->
<script lang="ts" generics="V extends string | number | boolean | null | undefined">
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import type { HTMLSelectAttributes } from 'svelte/elements';
	import { controlStyle, currentField } from './form.svelte.ts';

	interface Props extends Omit<HTMLSelectAttributes, 'class' | 'value' | 'multiple'> {
		value: V;
		options: readonly { value: V; label: string; disabled?: boolean }[];
		/** For a select outside a `Field`. */
		label?: string;
		class?: string;
	}
	let { value = $bindable(), options, label, class: classes = '', ...rest }: Props = $props();
	const field = currentField();
</script>

<span class={['relative block', classes]}>
	<select {...field?.attributes} aria-label={label} {...rest} bind:value class={[controlStyle, 'appearance-none pr-9']}>
		{#each options as option (option.value)}
			<option value={option.value} disabled={option.disabled}>{option.label}</option>
		{/each}
	</select>
	<ChevronDown class="pointer-events-none absolute top-1/2 right-2.5 size-4 -translate-y-1/2 text-ink-2" />
</span>
