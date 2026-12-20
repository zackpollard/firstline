<!-- What a job has to do to be heard. The address is only here right after it was made. -->
<script lang="ts">
	import type { Monitor } from '#lib/api/index.ts';
	import { whenItFires, monitorValues } from '#lib/config/monitors.ts';
	import { heartbeatSetup, NO_ADDRESS } from '#lib/config/setup.ts';
	import Steps from '#lib/config/Steps.svelte';
	import { Button, Notice } from '#lib/ui/index.ts';

	interface Props {
		monitor: Monitor;
		url?: string | undefined;
		onreplace: () => unknown;
		onclose: () => void;
	}
	let { monitor, url, onreplace, onclose }: Props = $props();
</script>

<div class="space-y-7">
	{#if url}
		<Notice tone="warn" title="Copy the address before you close this">
			It works like a password. Firstline keeps only a fingerprint, so it can't show it again. If it gets lost, you can replace
			it.
		</Notice>
	{:else}
		<Notice title="The address was only shown once">
			Wherever it says {NO_ADDRESS}, use the one you copied then. It ends in {monitor.tokenHint}.
			{#snippet actions()}<Button size="small" needs="admin" onclick={() => void onreplace()}>
					Replace the address
				</Button>{/snippet}
		</Notice>
	{/if}
	<Steps steps={heartbeatSetup(url)} choice />
	<p class="border-t border-line pt-4">{whenItFires(monitorValues(monitor))}</p>
	<Button look="primary" onclick={onclose}>Done</Button>
</div>
