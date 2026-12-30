<!-- What this incident needs from a person, before anything else on the page. Gone when there's nothing. -->
<script lang="ts">
	import type { ToolCall } from '#lib/api/index.ts';
	import { plural } from '#lib/format.ts';
	import Approval from '#lib/needs/Approval.svelte';
	import { needs } from '#lib/needs/needs.svelte.ts';
	import PageCall from '#lib/needs/PageCall.svelte';
	import Question from '#lib/needs/Question.svelte';
	import { session } from '#lib/session.svelte.ts';
	import { focusIfLost } from '#lib/ui/index.ts';
	import Change from './Change.svelte';
	import ApproveSimilar from './ApproveSimilar.svelte';
	import { useRoom } from './room.svelte.ts';

	const room = useRoom();
	const changes = $derived.by(() => {
		const list = room.room.changes ?? [];
		const active = (change: (typeof list)[number]) => ['waiting', 'starting', 'running'].includes(change.state);
		return list.toSorted((a, b) => Number(active(b)) - Number(active(a)));
	});
	// Resolving ends all of it at once, a moment before the list of what's waiting says so.
	const group = $derived(room.resolved ? undefined : needs.groups.find((g) => g.incidentId === room.id));
	const rest = $derived(
		group?.needs.filter((need) => need.kind !== 'page' && !(need.kind === 'approval' && need.call.tool === 'propose_change')) ??
			[]
	);
	// The room's copy knows how its messages went.
	const page = $derived(room.page ?? group?.page);
	// A page about an approval or a question that's right here is the same thing to do, not another one.
	const covered = $derived(
		page !== undefined && rest.length > 0 && page.reasons.every((reason) => rest.some((need) => need.id === reason.refId))
	);
	const count = $derived(rest.length + (page && !covered ? 1 : 0));

	// Where the link in an approval's page leads. The router gets here before the room has loaded, which puts more above
	// this. Only once, or whatever comes in later would take people away from what they're reading.
	let arrived = false;
	$effect(() => {
		if (arrived || !needs.sure || !(room.story || room.storyError)) return;
		arrived = true;
		if (location.hash === '#needs') document.getElementById('needs')?.scrollIntoView({ block: 'start' });
	});

	let similar = $state.raw<ToolCall>();
	// What was dealt with disappears along with the button that had the focus. Reading goes on at the heading above.
	// A dialog that was opened from it keeps the focus until it's closed.
	let dealtWith = $state<string>();
	$effect(() => {
		if (!dealtWith || similar || page?.id === dealtWith || rest.some((need) => need.id === dealtWith)) return;
		dealtWith = undefined;
		focusIfLost(() => document.getElementById('needs-title') ?? document.querySelector('h1'));
	});
	function done(id: string) {
		dealtWith = id;
		return room.refresh();
	}
</script>

{#each changes as change (change.id)}<Change {change} />{/each}
{#if count}
	<section
		id="needs"
		aria-labelledby="needs-title"
		class="mt-6 scroll-mt-24 border-t-4 border-call motion-safe:animate-[rise_.2s_var(--ease-out)]"
	>
		<h2 id="needs-title" tabindex="-1" class="pt-3 text-2xl text-call-text outline-none">
			{#if session.can('responder')}
				{plural(count, 'thing')}
				{count === 1 ? 'needs' : 'need'} you
			{:else}Waiting for a responder{/if}
		</h2>
		<div class="divide-y divide-line-strong border-b border-line-strong">
			{#if page}
				<div class="py-4"><PageCall {page} beside={rest.map((need) => need.id)} onacknowledged={() => void done(page.id)} /></div>
			{/if}
			{#each rest as need (need.id)}
				<div class="py-4">
					{#if need.kind === 'approval'}
						<Approval call={need.call} ondecided={() => void done(need.id)} onsimilar={() => (similar = need.call)} />
					{:else if need.kind === 'question'}<Question question={need.question} onanswered={() => void done(need.id)} />{/if}
				</div>
			{/each}
		</div>
	</section>
{/if}

{#if similar}<ApproveSimilar call={similar} ondecided={done} onclose={() => (similar = undefined)} />{/if}
