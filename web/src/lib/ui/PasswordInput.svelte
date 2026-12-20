<script lang="ts">
	import Eye from '@lucide/svelte/icons/eye';
	import EyeOff from '@lucide/svelte/icons/eye-off';
	import type { ComponentProps } from 'svelte';
	import IconButton from './IconButton.svelte';
	import Input from './Input.svelte';

	interface Props extends Omit<ComponentProps<typeof Input>, 'type' | 'mono' | 'value'> {
		value?: string;
	}
	let { value = $bindable(''), ...rest }: Props = $props();
	let shown = $state(false);
</script>

<div class="relative">
	<Input {...rest} type={shown ? 'text' : 'password'} bind:value spellcheck={false} autocapitalize="none" class="pr-12" />
	<IconButton
		label={shown ? 'Hide it' : 'Show it'}
		icon={shown ? EyeOff : Eye}
		size="small"
		class="absolute! top-1/2 right-1 -translate-y-1/2 active:-translate-y-1/2!"
		onclick={() => {
			shown = !shown;
		}}
	/>
</div>
