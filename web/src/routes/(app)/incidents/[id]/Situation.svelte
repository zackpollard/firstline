<!-- What's broken and since when, how bad it is, who has it and what the responder is doing: the first glance. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { duration, visible } from '#lib/format.ts';
	import { lasted } from '#lib/room/incident.ts';
	import { BackLink, Button, Elapsed, Glyph, Status, Time } from '#lib/ui/index.ts';
	import { toneMark } from '#lib/ui/tones.ts';
	import OwnerDialog from './OwnerDialog.svelte';
	import Plate from './Plate.svelte';
	import { useRoom } from './room.svelte.ts';
	import SeverityDialog from './SeverityDialog.svelte';
	import StatusDialog from './StatusDialog.svelte';

	const room = useRoom();
	const incident = $derived(room.incident);
	let changing = $state<'severity' | 'status' | 'owner'>();

	const reopened = $derived(incident.activeSince !== incident.openedAt);
	const today = $derived(new Date(incident.activeSince).toDateString() === new Date().toDateString());

	// A summary can be a few paragraphs. At first it's only as much as someone takes in at a glance.
	let whole = $state(false);
	const long = $derived(incident.summary.length > 320);
</script>

<header>
	<BackLink href={resolve('incidents')} label="Incidents" />
	<h1 tabindex="-1" class="text-4xl max-md:text-[2.75rem]">{incident.title}</h1>
	<p class="sign mt-2 text-xl text-ink-2">
		<span class="figures">#{incident.number}</span>
		{#if room.resolved && incident.resolvedAt}
			resolved <Time at={incident.resolvedAt} /> after
			<span class="figures">{duration(lasted(incident))}</span>{#if reopened}, and it came back in between{/if}
		{:else}
			{reopened ? 'open again for' : 'open for'}
			<Elapsed since={incident.activeSince} class="text-ink" />, since
			<Time at={incident.activeSince} as={today ? 'clock' : 'full'} />
		{/if}
	</p>

	<div class="mt-4 grid grid-cols-2 border-y border-line-strong sm:grid-cols-3">
		<Plate
			label="Severity"
			narrow="hide"
			does="Change the severity"
			fixed={room.resolved}
			onclick={() => (changing = 'severity')}
			class="border-r border-line-strong"
		>
			<Status group="severity" value={incident.severity} class="font-semibold!" />
		</Plate>
		<Plate
			label="Status"
			narrow="hide"
			does="Change the status"
			fixed={room.resolved}
			onclick={() => (changing = 'status')}
			class="border-line-strong sm:border-r"
		>
			<Status group="incidentStatus" value={incident.status} class="font-semibold!" />
		</Plate>
		<Plate
			label="Who has it"
			narrow="inline"
			does="Change who has it"
			fixed={room.resolved}
			onclick={() => (changing = 'owner')}
			class="max-sm:col-span-2 max-sm:border-t max-sm:border-line-strong"
		>
			{room.owner}
		</Plate>
	</div>

	{#each incident.mergedFrom ?? [] as other (other.id)}
		<p class="mt-2 wrap-anywhere">
			Also covers <a class="link" href={resolve(`incidents/${other.number}`)}>#{other.number} {visible(other.title ?? '')}</a>
		</p>
	{/each}

	{#if incident.summary}
		<p class="mt-4 max-w-prose text-lg whitespace-pre-line">
			{long && !whole ? `${incident.summary.slice(0, 280).trimEnd()}…` : incident.summary}
			{#if long}
				<button type="button" class="link" onclick={() => (whole = !whole)}>
					{whole ? 'Show less' : 'Show all of it'}
				</button>
			{/if}
		</p>
	{/if}

	{#if !room.resolved && room.story}
		<div class="mt-4 flex items-start gap-3">
			<Glyph shape={room.doing.shape} class="mt-[0.3em] {toneMark[room.doing.tone]}" />
			<div class="min-w-0 flex-1">
				<p><span class="text-ink-2">The responder:</span> <span class="font-semibold">{room.doing.says}</span></p>
				<!-- What it's waiting for is right below on phones, where every line counts. -->
				<p class={['line-clamp-3 text-ink-2', room.doing.needsPerson && room.liveRun && 'max-sm:hidden']}>{room.doing.detail}</p>
			</div>
			{#if !room.liveRun}
				<Button size="small" needs="responder" onclick={() => room.startResponder()}>
					{room.run ? 'Put it back on' : 'Put it on this'}
				</Button>
			{/if}
		</div>
	{/if}
	{#if room.quiet && room.story}
		<!-- Once nothing fails, this is what decides whether someone can go back to bed. -->
		<p class="mt-3 flex items-start gap-3">
			<Glyph shape={room.endsByItself ? 'ok' : 'hold'} class="mt-[0.3em] {toneMark[room.endsByItself ? 'ok' : 'warn']}" />
			<span class="min-w-0 max-w-prose">{room.ends}</span>
		</p>
	{/if}
</header>

{#if changing === 'severity'}<SeverityDialog onclose={() => (changing = undefined)} />
{:else if changing === 'status'}<StatusDialog onclose={() => (changing = undefined)} />
{:else if changing === 'owner'}<OwnerDialog onclose={() => (changing = undefined)} />{/if}
