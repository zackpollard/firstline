<script lang="ts">
	import type { HTMLTextareaAttributes } from 'svelte/elements';
	import { controlStyle, currentField } from './form.svelte.ts';

	interface Props extends Omit<HTMLTextareaAttributes, 'class'> {
		value?: string | undefined;
		mono?: boolean;
		class?: string;
	}
	let { value = $bindable(''), mono = false, rows = 3, class: classes = '', ...rest }: Props = $props();
	const field = currentField();
</script>

<!-- Grows with its text where the browser can, from `rows` up to most of the screen. -->
<textarea
	{...field?.attributes}
	{...rest}
	{rows}
	bind:value
	class={[controlStyle, 'field-sizing-content max-h-[60dvh] resize-y py-2', mono && 'font-mono text-[0.95em]', classes]}
	style:min-height="{Number(rows) * 1.5 + 1}em"></textarea>
