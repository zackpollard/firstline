<!-- A dialog on the side of the page, for details or a longer form. On phones it comes up from the bottom. -->
<script lang="ts">
	import type { ComponentProps } from 'svelte';
	import Dialog from './Dialog.svelte';

	let { open = $bindable(), ...rest }: Omit<ComponentProps<typeof Dialog>, 'place'> = $props();
</script>

<Dialog bind:open place="side" {...rest} />
