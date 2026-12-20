<!-- Whether a host can be reached now. With `seen` it also says for how long it couldn't. -->
<script lang="ts">
	import type { Runner } from '#lib/api/index.ts';
	import { Status, Time } from '#lib/ui/index.ts';

	let { runner, seen = false }: { runner: Pick<Runner, 'online' | 'revokedAt' | 'lastSeenAt'>; seen?: boolean } = $props();
	const state = $derived(runner.revokedAt ? 'revoked' : runner.online ? 'online' : 'offline');
</script>

<Status group="runnerState" value={state} />
{#if seen && state === 'offline' && runner.lastSeenAt}
	<Time at={runner.lastSeenAt} as="lasting" class="text-ink-2" />
{/if}
