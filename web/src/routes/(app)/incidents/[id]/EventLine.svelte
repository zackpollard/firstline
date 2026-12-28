<!-- Something from the timeline: a status, a check, a page, who has it. -->
<script lang="ts">
	import BookText from '@lucide/svelte/icons/book-text';
	import Bot from '@lucide/svelte/icons/bot';
	import Globe from '@lucide/svelte/icons/globe';
	import Info from '@lucide/svelte/icons/info';
	import Merge from '@lucide/svelte/icons/merge';
	import PhoneCall from '@lucide/svelte/icons/phone-call';
	import Settings2 from '@lucide/svelte/icons/settings-2';
	import UserRound from '@lucide/svelte/icons/user-round';
	import type { Component } from 'svelte';
	import type { TimelineEntry } from '#lib/api/index.ts';
	import { names } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { Glyph, Status } from '#lib/ui/index.ts';
	import { words } from '#lib/words.ts';
	import By from './By.svelte';
	import { wordsOf } from './entry.ts';
	import Line from './Line.svelte';
	import { useRoom } from './room.svelte.ts';
	import { mergedInto, reference } from './story.ts';

	let { entry }: { entry: TimelineEntry } = $props();
	const room = useRoom();

	const icons: Partial<Record<TimelineEntry['kind'], Component<{ class?: string }>>> = {
		owner: UserRound,
		page: PhoneCall,
		responder: Bot,
		update: Globe,
		postmortem: BookText,
		settings: Settings2
	};
	const Icon = $derived(icons[entry.kind] ?? Info);
	const to = $derived(reference(entry, 'to'));

	/** The suggested rule that this is about. */
	const suggestion = $derived(room.room.suggestions.find((it) => it.id === reference(entry, 'toolCallId')));

	const said = $derived(
		wordsOf(
			entry,
			{ user: names.user, component: names.component, check: (id) => room.detail.checks.find((c) => c.id === id)?.name },
			room.timeline
		)
	);
	// The timeline writes a status as the API spells it. Here it reads like everywhere else.
	const title = $derived.by(() => {
		if (entry.kind === 'status' && to in words.incidentStatus) return 'Status:';
		// "Severity locked at major" changes nothing but who decides.
		if (entry.kind === 'severity' && to in words.severity && reference(entry, 'from') !== to) return 'Severity:';
		return said.text;
	});
	// Entries about recovering that aren't one: a check someone called wrong, and what keeps the incident open.
	const doubtful = $derived(
		entry.kind === 'recovery' && (reference(entry, 'from') !== '' || entry.title.startsWith('A hand-set impact'))
	);
	const body = $derived(visible(entry.body).trim());
	const short = $derived(body.length <= 140 && !body.includes('\n'));
</script>

{#snippet mark()}
	{#if entry.kind === 'alert'}<Glyph shape="stop" class="text-bad" />
	{:else if doubtful}<Glyph shape="hold" class="text-ink-2" />
	{:else if mergedInto(entry)}<Merge class="size-[1em] text-work" />
	{:else if entry.kind === 'recovery' || entry.kind === 'resolved'}<Glyph shape="ok" class="text-ok" />
	{:else if entry.kind === 'opened' || entry.kind === 'reopened'}<Glyph shape="warn" class="text-warn" />
	{:else if entry.kind === 'approval'}<Glyph shape="flag" class="text-ink-2" />
	{:else}<Icon class="size-[1em]" />{/if}
{/snippet}
{#snippet rest()}<p class="whitespace-pre-wrap text-ink-2">{body}</p>{/snippet}

<Line {mark} more={body && !short ? rest : undefined}>
	{#if said.by === 'first'}<By actor={entry.actor} />{' '}{/if}{title}{#if title === 'Status:'}{' '}<Status
			group="incidentStatus"
			value={to as keyof typeof words.incidentStatus}
		/>
	{:else if title === 'Severity:'}{' '}<Status
			group="severity"
			value={to as keyof typeof words.severity}
		/>{/if}{#if said.by === 'source'}<span class="text-ink-2">
			, according to <By actor={entry.actor} />
		</span>{:else if said.by === 'last'}{' '}<span class="text-ink-2">
			by <By actor={entry.actor} client={suggestion?.client} />
		</span>{/if}
	{#if body && short}<span class="block text-ink-2">{body}</span>{/if}
</Line>
{#if suggestion?.state === 'open' && !room.incident.mergedInto}<p class="mt-0.5 pl-[1.6rem]">
		<a href="#later" class="link">Look at it when you have time</a>
	</p>{/if}
