<!-- Points out what outsiders weren't meant to read, before it's published, and what the server won't let out at all. -->
<script lang="ts" module>
	import { shared } from '#lib/data/index.ts';
	import { forbiddenPhrase, privateDetails } from '#lib/room/public.ts';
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

	/** The word in a text that nobody may publish, whoever writes it. The server refuses it. */
	export const forbiddenIn = (text: string): string | undefined =>
		forbiddenPhrase(text, shared.settings.data?.statusPage.neverSay ?? []);

	/** What the button says when there's something private in a text that someone may publish all the same. */
	export const publishes = (text: string, usual: string): string =>
		!forbiddenIn(text) && privateIn(text).length ? 'Publish it anyway' : usual;
</script>

<script lang="ts">
	import { listed } from '#lib/format.ts';
	import { Notice } from '#lib/ui/index.ts';

	let { text }: { text: string } = $props();
	const found = $derived(privateIn(text));
	const never = $derived(forbiddenIn(text));
</script>

{#if never}
	<Notice tone="bad" live title="This can't be published">
		“{never}” must never go public, whoever writes it. Say it without that.{session.can('admin')
			? ' The list of these words is in the status page settings.'
			: ''}
	</Notice>
{:else if found.length}
	<Notice tone="warn" live title="This tells outsiders something private">
		It has {listed(found, 4)}. You can publish it anyway.
	</Notice>
{/if}
