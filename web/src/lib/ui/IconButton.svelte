<!-- A button with only an icon. The label is required: it's the accessible name and the tooltip. -->
<script lang="ts">
	import type { Component, ComponentProps } from 'svelte';
	import Button from './Button.svelte';

	interface Props extends Omit<ComponentProps<typeof Button>, 'children' | 'icon' | 'title' | 'aria-label'> {
		label: string;
		icon: Component<{ class?: string }>;
	}
	let { label, look = 'quiet', size = 'normal', class: classes = '', ...rest }: Props = $props();
</script>

<Button
	{...rest}
	{look}
	{size}
	aria-label={label}
	title={label}
	class={[size === 'small' ? 'w-8 px-0! pointer-coarse:w-10' : 'w-9.5 px-0! pointer-coarse:w-11', classes].join(' ')}
/>
