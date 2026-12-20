<!-- Points out what outsiders weren't meant to read, before it's published. -->
<script lang="ts" module>
	import { shared } from '#lib/data/index.ts';
	import { privateDetails } from '#lib/room/public.ts';
	import { session } from '#lib/session.svelte.ts';

	/** Private details in a text, judged by this install's own components, runners and words. */
	export function privateIn(text: string): string[] {
		const { statusUrl } = session.me;
		return privateDetails(text, {
			names: [
				...(shared.components.data ?? []).filter((c) => !c.public).map((c) => c.name),
				...(shared.runners.data ?? []).map((r) => r.name),
				...(shared.settings.data?.statusPage.privateMatches ?? [])
			],
			allowedHosts: statusUrl ? [new URL(statusUrl).hostname] : []
		});
	}
</script>

<script lang="ts">
	import { listed } from '#lib/format.ts';
	import { Notice } from '#lib/ui/index.ts';

	let { text }: { text: string } = $props();
	const found = $derived(privateIn(text));
</script>

{#if found.length}
	<Notice tone="warn" live title="This tells outsiders something private">
		It has {listed(found, 4)}. You can publish it anyway.
	</Notice>
{/if}
