<!-- Something from the timeline: a status, a check, a page, who has it. -->
<script lang="ts">
	import BookText from '@lucide/svelte/icons/book-text';
	import Bot from '@lucide/svelte/icons/bot';
	import Globe from '@lucide/svelte/icons/globe';
	import Info from '@lucide/svelte/icons/info';
	import PhoneCall from '@lucide/svelte/icons/phone-call';
	import Settings2 from '@lucide/svelte/icons/settings-2';
	import UserRound from '@lucide/svelte/icons/user-round';
	import type { Component } from 'svelte';
	import type { TimelineEntry } from '#lib/api/index.ts';
	import { visible } from '#lib/format.ts';
	import { Glyph, Status } from '#lib/ui/index.ts';
	import { words } from '#lib/words.ts';
	import By from './By.svelte';
	import Line from './Line.svelte';
	import { reference } from './story.ts';

	let { entry }: { entry: TimelineEntry } = $props();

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

	// The timeline writes a status as the API spells it. Here it reads like everywhere else.
	const title = $derived.by(() => {
		if (entry.kind === 'status' && to in words.incidentStatus) return 'Status:';
		// "Severity locked at major" changes nothing but who decides.
		if (entry.kind === 'severity' && to in words.severity && reference(entry, 'from') !== to) return 'Severity:';
		return visible(entry.title);
	});
	// Entries about recovering that aren't one: a check someone called wrong, and what keeps the incident open.
	const doubtful = $derived(
		entry.kind === 'recovery' && (reference(entry, 'from') !== '' || entry.title.startsWith('A hand-set impact'))
	);
	// "A person took ownership" leaves out the part that matters: who.
	const owner = $derived(entry.kind === 'owner' && entry.actor.kind === 'user' ? to : undefined);
	const body = $derived(visible(entry.body).trim());
	const short = $derived(body.length <= 140 && !body.includes('\n'));
	// Whoever did it, unless it was Firstline itself or the title starts with their name already.
	const by = $derived(entry.actor.kind !== 'system' && !(entry.kind === 'page' && / has it, /.test(entry.title)));
</script>

{#snippet mark()}
	{#if entry.kind === 'alert'}<Glyph shape="stop" class="text-bad" />
	{:else if doubtful}<Glyph shape="hold" class="text-ink-2" />
	{:else if entry.kind === 'recovery' || entry.kind === 'resolved'}<Glyph shape="ok" class="text-ok" />
	{:else if entry.kind === 'opened' || entry.kind === 'reopened'}<Glyph shape="warn" class="text-warn" />
	{:else if entry.kind === 'approval'}<Glyph shape="flag" class="text-ink-2" />
	{:else}<Icon class="size-[1em]" />{/if}
{/snippet}
{#snippet rest()}<p class="whitespace-pre-wrap text-ink-2">{body}</p>{/snippet}

<Line {mark} more={body && !short ? rest : undefined}>
	{#if owner}
		<By actor={entry.actor} />
		{owner === 'user' ? 'took it' : owner === 'agent' ? 'gave it to the responder' : 'let go of it'}
	{:else}
		{title}
		{#if title === 'Status:'}<Status group="incidentStatus" value={to as keyof typeof words.incidentStatus} />
		{:else if title === 'Severity:'}<Status group="severity" value={to as keyof typeof words.severity} />{/if}
		{#if by}<span class="text-ink-2">by <By actor={entry.actor} /></span>{/if}
	{/if}
	{#if body && short}<span class="block text-ink-2">{body}</span>{/if}
</Line>
