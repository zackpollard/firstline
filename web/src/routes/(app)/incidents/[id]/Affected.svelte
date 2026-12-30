<!-- What the incident does to each component, and the checks that say so. -->
<script lang="ts">
	import ExternalLink from '@lucide/svelte/icons/external-link';
	import Plus from '@lucide/svelte/icons/plus';
	import { resolve } from '$app/paths';
	import type { IncidentComponent } from '#lib/api/index.ts';
	import { problemOf } from '#lib/config/checks.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { dotted, visible, webLink } from '#lib/format.ts';
	import { byHand, hit, was } from '#lib/room/affected.ts';
	import { Button, Empty, Section, Status, Time } from '#lib/ui/index.ts';
	import ImpactDialog from './ImpactDialog.svelte';
	import { useRoom } from './room.svelte.ts';

	const room = useRoom();
	const parts = $derived(room.incident.components.toSorted((a, b) => Number(b.root) - Number(a.root)));
	const isPublic = (id: string) => shared.components.data?.find((c) => c.id === id)?.public;

	let changing = $state.raw<{ part?: IncidentComponent }>();
	// What's fine again needs no line each, once there are many.
	let all = $state(false);
	const checks = $derived(all ? room.checks : room.checks.slice(0, 6));
</script>

<Section title={room.resolved ? 'What was affected' : "What's affected"}>
	{#snippet actions()}
		{#if !room.resolved}
			<Button size="small" icon={Plus} needs="responder" onclick={() => void (changing = {})}>Add a component</Button>
		{/if}
	{/snippet}
	{#if parts.length}
		<ul class="divide-y divide-line border-y border-line">
			{#each parts as part (part.componentId)}
				<li class="flex min-h-12 items-center gap-x-3 py-2">
					<div class="min-w-0 flex-1">
						<p>
							<a href={resolve(`components/${part.componentId}`)} class="link font-semibold">
								{names.component(part.componentId)}
							</a>{#if part.root && parts.length > 1}<span class="text-ink-2">, the likely cause</span>{/if}
						</p>
						<p class="text-sm text-ink-2">
							{dotted([
								isPublic(part.componentId) ? 'On the status page' : 'Internal',
								!room.resolved && part.recoveredAt && was(part).toLowerCase(),
								!part.recoveredAt && !part.manualImpact && part.impact !== 'none' && 'by its checks'
							])}{#if part.recoveredAt && !room.incident.mergedInto}, {part.unproven ? 'cleared' : 'recovered'}
								<Time at={part.recoveredAt} />{/if}
						</p>
						{#if byHand(part)}<p class="text-sm text-ink-2">{byHand(part)}</p>{/if}
					</div>
					{#if room.resolved}<Status group="impact" value={hit(part)} label={was(part)} />
					{:else if part.unproven}<Status group="impact" value="none" label="No longer affected" />
					{:else if part.recoveredAt}<Status group="componentStatus" value="operational" label="Recovered" />
					{:else}<Status group="impact" value={part.impact} />{/if}
					{#if !room.resolved}
						<Button size="small" look="quiet" needs="responder" onclick={() => void (changing = { part })}>
							Change<span class="sr-only">{' '}{names.component(part.componentId)}</span>
						</Button>
					{/if}
				</li>
			{/each}
		</ul>
	{:else}
		<p class="text-ink-2">No component {room.resolved ? 'was' : 'is'} affected, as far as anyone has said.</p>
	{/if}

	{#if room.checks.length}
		<h3 class="mt-5 mb-1 text-base">Checks</h3>
		<ul class="divide-y divide-line border-y border-line">
			{#each checks as { check, link, failing } (check.id)}
				{const problem = $derived(problemOf(check))}
				<li class="flex items-start gap-3 py-2">
					<Status
						group="checkState"
						value={failing ? 'firing' : check.state === 'firing' ? 'unknown' : check.state}
						look="glyph"
						class="mt-[0.3em]"
					/>
					<div class="min-w-0 flex-1">
						<p>
							{#if problem}
								<a href={resolve(`signals/monitors/${problem.monitorId}`)} class="link font-semibold">
									{visible(check.name)}
								</a>
							{:else}
								<span class="font-semibold">{visible(check.name)}</span>
							{/if}
							<span class="text-ink-2">
								{#if failing}failing since <Time at={check.stateSince} as="clock" />
								{:else if link.clearedAt}{check.state === 'ok' ? 'fine' : 'cleared'} <Time at={link.clearedAt} as="lasting" />
								{:else if check.muted}muted{/if}
							</span>
						</p>
						{#if check.summary}<p class="line-clamp-2 text-sm break-words text-ink-2">{visible(check.summary)}</p>{/if}
					</div>
					{#if webLink(check.url)}
						<a
							href={webLink(check.url)}
							target="_blank"
							rel="noopener noreferrer"
							class="grid size-9 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-hover hover:text-ink pointer-coarse:size-11"
							aria-label="Open {check.name} where it comes from"
						>
							<ExternalLink class="size-4" />
						</a>
					{/if}
				</li>
			{/each}
		</ul>
		{#if room.checks.length > checks.length}
			<Button size="small" look="quiet" class="mt-1" onclick={() => void (all = true)}>
				Show all {room.checks.length} checks
			</Button>
		{/if}
	{:else if !parts.length && !room.incident.mergedInto}
		<Empty title="No checks either">
			Someone opened this by hand. Add the components that don't work, so the status page is right.
		</Empty>
	{/if}
</Section>

{#if changing && !room.incident.mergedInto}<ImpactDialog part={changing.part} onclose={() => (changing = undefined)} />{/if}
