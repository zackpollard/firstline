<script lang="ts">
	import { Tooltip } from 'bits-ui';
	import '../app.css';
	import { theme } from '#lib/theme.svelte.ts';
	import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
	import Toaster from '#lib/ui/Toaster.svelte';

	let { children } = $props();
	$effect(() => theme.follow());
</script>

<Tooltip.Provider>
	{@render children()}
	<ConfirmHost />
	<Toaster />
</Tooltip.Provider>
