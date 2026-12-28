<!-- Everything that needs a person, by incident, with the means to deal with it on the spot. -->
<script lang="ts">
	import { afterNavigate } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { plural } from '#lib/format.ts';
	import MergedInto from '#lib/room/MergedInto.svelte';
	import { Empty, Sheet, Status } from '#lib/ui/index.ts';
	import Approval from './Approval.svelte';
	import { incidentOf, needs } from './needs.svelte.ts';
	import PageCall from './PageCall.svelte';
	import Question from './Question.svelte';

	const title = $derived(
		needs.count ? `${plural(needs.count, 'thing')} ${needs.count === 1 ? 'needs' : 'need'} you` : 'Nothing needs you'
	);
	afterNavigate(() => (needs.open = false));
</script>

<Sheet bind:open={needs.open} title={needs.count === needs.total ? title : 'Waiting for a responder'}>
	{#each needs.groups as group (group.incidentId)}
		{const incident = $derived(incidentOf(group.incidentId))}
		<section class="mb-8 last:mb-0">
			<h3 class="text-xl">
				{#if incident}
					<a href={resolve(`incidents/${incident.number}`)} class="link">
						<span class="figures">#{incident.number}</span>
						{incident.title}
					</a>
				{:else if group.incidentId}
					<a href={resolve(`incidents/${group.incidentId}`)} class="link">Open the incident</a>
				{:else}
					Outside any incident
				{/if}
			</h3>
			{#if incident}<p class="mt-1 flex gap-4">
					<Status group="severity" value={incident.severity} />{#if incident.mergedInto}<MergedInto
							into={incident.mergedInto}
						/>{:else}<Status group="incidentStatus" value={incident.status} />{/if}
				</p>{/if}
			{#if group.page && !group.needs.some((need) => need.kind === 'page')}
				<!-- The needs below explain it, so it isn't counted. Stopping the paging first is still worth a button. -->
				<div class="mt-4 border-t border-line pt-4"><PageCall page={group.page} beside={group.needs.map((n) => n.id)} /></div>
			{/if}
			{#each group.needs as need (need.id)}
				<div class="mt-4 border-t border-line pt-4">
					{#if need.kind === 'approval' && need.call.tool === 'propose_change'}
						<a
							class="link"
							href={resolve(`incidents/${incident?.number ?? group.incidentId}`) + '#change-' + need.id}
							onclick={() => (needs.open = false)}
						>
							Review the proposed change
						</a>
					{:else if need.kind === 'approval'}<Approval call={need.call} />
					{:else if need.kind === 'question'}<Question question={need.question} />
					{:else}<PageCall page={need.page} beside={group.needs.map((n) => n.id)} />{/if}
				</div>
			{/each}
		</section>
	{:else}
		<Empty title="Nothing needs you" tone="ok">
			Approvals, questions from the responder and pages show up here the moment they come in.
		</Empty>
	{/each}
</Sheet>
