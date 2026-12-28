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
	{#if room.resolved && !room.incident.mergedInto}<Ending />{/if}
	<Learning />
	<Affected />
	{#if !room.incident.mergedInto}<Outside />{/if}
	{#if room.detail.runbooks.length}<Runbooks />{/if}
	<Memories />
	{#if !room.incident.mergedInto}<ResponderDetails />{/if}
	{#if !room.resolved}<Ending />{/if}
</div>
