<script lang="ts">
	import { resolve } from '$app/paths';
	import { api, call as request, type ToolCall } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { names, resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import MergedInto from '#lib/room/MergedInto.svelte';
	import { argsInShort, byDay, joined, olderThan, wanted, type Show } from '#lib/people/activity.ts';
	import { Button, Empty, Loadable, PageTitle, Section, Select, Sheet, Time, Who } from '#lib/ui/index.ts';
	import CallStatus from '#lib/parts/CallStatus.svelte';
	import CallDetails from './CallDetails.svelte';

	const PAGE = 50;
	const load = (before?: number, signal?: AbortSignal) =>
		request(
			api.GET('/api/v1/toolcalls', { params: { query: { limit: PAGE, ...(before && { before }) } }, ...(signal && { signal }) })
		);
	const newest = resource((signal) => load(undefined, signal), { on: ['toolcall.changed'], every: 2_000 });
	const incidents = resource((signal) => request(api.GET('/api/v1/incidents', { params: { query: { limit: 200 } }, signal })), {
		on: ['incident.opened', 'incident.merged', 'incident.reopened']
	});

	let older = $state.raw<ToolCall[]>([]);
	let ended = $state(false);
	const calls = $derived(joined(newest.data ?? [], older));
	async function more() {
		const found = await load(olderThan(calls));
		older = joined(older, found);
		ended = found.length < PAGE;
	}

	let show = $state<Show>('all');
	const shown = $derived(calls.filter((call) => wanted(call, show)));
	const choices = [
		{ value: 'all' as const, label: 'Every action' },
		{ value: 'changes' as const, label: 'Only what changes something' },
		{ value: 'refused' as const, label: "Only what didn't get to run" },
		{ value: 'failed' as const, label: 'Only what failed' }
	];

	let open = $state(false);
	let picked = $state<string>();
	const chosen = $derived(calls.find((call) => call.id === picked));
	const incident = (id: string) => incidents.data?.find((i) => i.id === id);
</script>

<PageTitle title="Activity · Responder" />
<Section
	title="Recent actions"
	help="Everything the responder, a connected agent or a person did through a tool, in every incident."
>
	{#snippet actions()}<Select label="Which actions" bind:value={show} options={choices} class="w-64 max-sm:w-full" />{/snippet}
	<Loadable from={newest}>
		{#snippet children()}
			{#each byDay(shown, slowClock.now) as group (group.day)}
				<h3 class="mt-6 border-b border-line-strong pb-1.5 text-lg first:mt-0">{group.day}</h3>
				<ul class="divide-y divide-line">
					{#each group.calls as call (call.id)}
						{const about = $derived(call.incidentId ? incident(call.incidentId) : undefined)}
						<li class="grid grid-cols-[3.25rem_minmax(0,1fr)] gap-x-4 py-3 md:grid-cols-[3.25rem_minmax(0,1fr)_14rem_10rem]">
							<span class="text-ink-2"><Time at={call.requestedAt} as="clock" /></span>
							<div class="min-w-0">
								<button
									type="button"
									class="link max-w-full text-left font-mono text-[0.95em] font-semibold break-all"
									onclick={() => {
										picked = call.id;
										open = true;
									}}
								>
									{visible(call.tool)}
								</button>
								{#if argsInShort(call.args)}
									<p class="truncate font-mono text-sm text-ink-2">{visible(argsInShort(call.args))}</p>
								{/if}
							</div>
							<p class="min-w-0 text-sm text-ink-2 max-md:col-start-2 max-md:mt-0.5">
								<Who actor={call.actor} />{#if call.runnerId}, on {names.runner(call.runnerId)}{/if}
								{#if call.incidentId}
									<a class="link block truncate" href={resolve(`incidents/${about?.number ?? call.incidentId}`)}>
										{about ? `#${about.number} ${about.title}` : 'An older incident'}
									</a>
									{#if about?.mergedInto}<MergedInto into={about.mergedInto} />{/if}
								{/if}
							</p>
							<p class="max-md:col-start-2 max-md:mt-1"><CallStatus {call} /></p>
						</li>
					{/each}
				</ul>
			{:else}
				<Empty title={calls.length ? 'None of them' : 'Nothing has happened yet'}>
					{#if calls.length}None of the {calls.length} most recent actions fit. Look further back, or at every action.
					{:else}When the responder looks at something or restarts it, it shows up here.{/if}
				</Empty>
			{/each}
			{#if !ended && (newest.data?.length ?? 0) >= PAGE}<div class="mt-6">
					<Button onclick={more}>Show older ones</Button>
				</div>{/if}
		{/snippet}
	</Loadable>
</Section>

{#if chosen}
	<Sheet bind:open title={chosen.tool} description={chosen.runnerId ? `On ${names.runner(chosen.runnerId)}` : ''}>
		<CallDetails call={chosen} />
	</Sheet>
{/if}
