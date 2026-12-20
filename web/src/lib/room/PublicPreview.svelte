<!-- How a text reads on the status page: its title, the status people see, and the text as it's formatted there. -->
<script lang="ts">
	import Globe from '@lucide/svelte/icons/globe';
	import type { Incident } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { publicStatus, publicTitle, type Titled } from '#lib/room/public.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Markdown } from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';

	interface Props {
		/** The incident, or enough of one that isn't open yet. */
		incident: Titled & { status: Incident['status']; number?: number };
		text: string;
		status?: Incident['status'];
		/** Replaces the title that outsiders see now. */
		title?: string;
		when?: string;
	}
	let { incident, text, status, title, when = 'just now' }: Props = $props();

	const shown = $derived(publicTitle({ ...incident, publicTitle: title ?? incident.publicTitle }, shared.components.data ?? []));
	const accent = $derived(shared.settings.data?.statusPage.accentColor);
	const stage = $derived(word('incidentStatus', publicStatus(status ?? incident.status)).label);
</script>

<figure class="min-w-0 border border-line-strong bg-surface">
	<figcaption class="flex items-center gap-2 border-b border-line-strong bg-sunken px-3.5 py-1.5 text-sm text-ink-2">
		<Globe class="size-3.5 shrink-0" />How it reads on your status page
	</figcaption>
	<div class="px-4 py-3.5">
		<p class="flex items-center gap-2 text-sm font-semibold">
			<span class="h-4 w-1 shrink-0" style:background={accent}></span>{session.me.statusTitle}
		</p>
		<p class="mt-3 text-sm text-ink-2">Incident {incident.number ?? ''}</p>
		<p class="text-xl font-bold">{shown}</p>
		<div class="mt-3 border-t border-line pt-3">
			<p><span class="font-bold">{stage}</span> <span class="ml-1 text-sm text-ink-2">{when}</span></p>
			{#if text.trim()}<Markdown {text} class="mt-1" />{:else}<p class="mt-1 text-ink-3">What you write shows up here.</p>{/if}
		</div>
	</div>
</figure>
