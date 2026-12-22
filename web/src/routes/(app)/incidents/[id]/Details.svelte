<!-- Everything about the incident that isn't urgent, each part with the means to change it. -->
<script lang="ts">
	import Learning from './Learning.svelte';
	import Memories from './Memories.svelte';
	import Affected from './Affected.svelte';
	import Ending from './Ending.svelte';
	import Outside from './Outside.svelte';
	import ResponderDetails from './ResponderDetails.svelte';
	import { useRoom } from './room.svelte.ts';
	import Runbooks from './Runbooks.svelte';

	const room = useRoom();
</script>

<div class="space-y-10">
	{#if room.resolved}<Ending />{/if}
	<Learning />
	<Affected />
	<Outside />
	{#if room.detail.runbooks.length}<Runbooks />{/if}
	<Memories />
	<ResponderDetails />
	{#if !room.resolved}<Ending />{/if}
</div>
