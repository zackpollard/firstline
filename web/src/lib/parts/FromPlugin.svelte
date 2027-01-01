<!-- Marks what came from a plugin, and says so when it doesn't count because the plugin is off. -->
<script lang="ts">
	import Puzzle from '@lucide/svelte/icons/puzzle';
	import { resolve } from '$app/paths';
	import { session } from '#lib/session.svelte.ts';

	let { from, monitor = false }: { from: { plugin?: string; paused?: boolean }; monitor?: boolean } = $props();
</script>

{#if from.plugin}
	<span class="inline-flex items-baseline gap-1 text-sm font-normal text-ink-2">
		<Puzzle class="size-3.5 shrink-0 self-center" />
		<span>
			From
			{#if session.can('admin')}<a class="link" href={resolve(`settings/plugins/${from.plugin}`)}>{from.plugin}</a>
			{:else}the plugin {from.plugin}{/if}{#if from.paused}, which is off{#if !monitor}, so this doesn't count{/if}{/if}
		</span>
	</span>
{/if}
