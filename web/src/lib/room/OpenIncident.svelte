<!-- One open incident in a list: what it is, how long it has been, and whether anyone is on it. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { Incident } from '#lib/api/index.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { listed } from '#lib/format.ts';
	import { headline, needs } from '#lib/needs/needs.svelte.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Elapsed, Glyph, Status } from '#lib/ui/index.ts';
	import { toneMark } from '#lib/ui/tones.ts';
	import { doing } from './responder.ts';

	let { incident }: { incident: Incident } = $props();

	const group = $derived(needs.groups.find((g) => g.incidentId === incident.id));
	const run = $derived(shared.overview.data?.liveRuns.find((r) => r.incidentId === incident.id));
	const asks = $derived({
		approvals: group?.needs.flatMap((need) => (need.kind === 'approval' ? [need.call] : [])) ?? [],
		questions: group?.needs.filter((need) => need.kind === 'question').length ?? 0,
		mine: session.can('responder')
	});
	const affected = $derived(incident.components.filter((c) => !c.recoveredAt).map((c) => names.component(c.componentId)));

	const who = $derived.by(() => {
		const it = run && doing(run, asks);
		if (incident.ownerKind === 'user') {
			const owner = incident.ownerId === session.user.id ? 'You have it' : `${names.user(incident.ownerId)} has it`;
			const helps = it && `, and the responder is ${it.says.charAt(0).toLowerCase()}${it.says.slice(1)}`;
			return { shape: 'ok' as const, tone: 'ok' as const, says: `${owner}${helps ?? ''}.` };
		}
		if (it) return { shape: it.shape, tone: it.tone, says: `The responder: ${it.says}.` };
		return { shape: 'warn' as const, tone: 'warn' as const, says: 'Nobody is on it.' };
	});
</script>

<li class="relative border-b border-line-strong py-4 hover:bg-hover/60">
	<div class="flex items-baseline justify-between gap-6">
		<h3 class="min-w-0 text-2xl">
			<a href={resolve(`incidents/${incident.number}`)} class="underline-offset-4 before:absolute before:inset-0 hover:underline">
				{incident.title}
			</a>
		</h3>
		<p class="shrink-0"><Elapsed since={incident.activeSince} class="sign text-xl" /><span class="sr-only"> open</span></p>
	</div>
	<p class="mt-1 flex flex-wrap items-center gap-x-4 gap-y-0.5">
		<span class="figures text-ink-2">#{incident.number}</span>
		<Status group="severity" value={incident.severity} />
		<Status group="incidentStatus" value={incident.status} />
		{#if affected.length}<span class="text-ink-2">{listed(affected, 4)}</span>{/if}
	</p>
	{#if group && session.can('responder')}
		<p class="mt-1.5 flex items-start gap-2 font-semibold text-call-text">
			<Glyph shape="flag" class="mt-[0.28em] text-call" />{headline(group)}
		</p>
	{/if}
	<p class="mt-1 flex items-start gap-2 text-ink-2">
		<Glyph shape={who.shape} class="mt-[0.28em] {toneMark[who.tone]}" />{who.says}
	</p>
</li>
