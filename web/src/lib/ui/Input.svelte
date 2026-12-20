<script lang="ts">
	import type { HTMLInputAttributes } from 'svelte/elements';
	import { controlStyle, currentField } from './form.svelte.ts';

	interface Props extends Omit<HTMLInputAttributes, 'class'> {
		value?: string | number | null | undefined;
		/** For hosts, paths, patterns and other text where every character counts. */
		mono?: boolean;
		class?: string;
	}
	let { value = $bindable(), mono = false, type = 'text', class: classes = '', ...rest }: Props = $props();
	const field = currentField();
	const exact = $derived(mono || type === 'email' || type === 'url');
</script>

<input
	{type}
	autocapitalize={exact ? 'none' : undefined}
	autocorrect={exact ? 'off' : undefined}
	spellcheck={exact ? false : undefined}
	{...field?.attributes}
	{...rest}
	bind:value
	class={[controlStyle, mono && 'font-mono text-[0.95em]', classes]}
/>
