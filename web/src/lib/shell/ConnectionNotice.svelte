<!-- Only there while the screen may be wrong: live updates are missing, or what needs a person couldn't be loaded. -->
<script lang="ts">
	import WifiOff from '@lucide/svelte/icons/wifi-off';
	import { live, shared } from '#lib/data/index.ts';
	import { clockTime } from '#lib/format.ts';
	import Button from '#lib/ui/Button.svelte';

	const blind = $derived(shared.waiting.error !== undefined);
</script>

<div role="status">
	{#if live.lost || blind}
		<div class="flex items-center gap-3 border-b-2 border-warn bg-warn-soft px-4 py-2 text-warn-text md:px-8">
			<WifiOff class="size-5 shrink-0" />
			<p class="min-w-0 flex-1">
				{#if live.lost}
					<strong class="font-semibold">Live updates lost.</strong>
					{#if live.lastConnected}This is how things were at {clockTime(live.lastConnected)}.{/if} Reconnecting.
				{:else}
					<strong class="font-semibold">Something may need you.</strong> The list of what does couldn't be loaded. Trying again.
				{/if}
			</p>
			<Button size="small" onclick={() => (live.lost ? live.reconnect() : shared.waiting.refresh())}>Try now</Button>
		</div>
	{/if}
</div>
