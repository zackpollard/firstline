<!-- How much of its limits the responder has used here, and what people let it do without asking. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { api, call, type Grant, type Run } from '#lib/api/index.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { compareTimes, duration, plural, visible } from '#lib/format.ts';
	import { patternInWords } from '#lib/room/grant.ts';
	import { usage } from '#lib/room/responder.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, confirm, Facts, Section, Status, Time, toast } from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';
	import { named, useRoom } from './room.svelte.ts';

	const room = useRoom();
	const limits = $derived(shared.settings.data?.responder);
	const responder = $derived(shared.overview.data?.responder);
	const run = $derived(room.run);
	const past = $derived(
		room.room.runs.filter((r) => r.id !== run?.id).toSorted((a, b) => compareTimes(b.createdAt, a.createdAt))
	);

	const withdraw = (grant: Grant) =>
		confirm({
			title: `Ask again before ${grant.tool}?`,
			body: 'The responder has to ask for similar calls again. What already ran stays as it is.',
			action: 'Ask again',
			run: async () => {
				await call(api.DELETE('/api/v1/grants/{id}', { params: { path: { id: grant.id } } }));
				toast.ok(`The responder asks before ${grant.tool} again.`);
				await room.refresh();
			}
		});
	const engines: Record<string, string> = { 'claude-code': 'Claude Code', anthropic: 'the Anthropic API' };
	const lasted = (r: Run) => (r.startedAt && r.endedAt ? Date.parse(r.endedAt) - Date.parse(r.startedAt) : 0);
</script>

{#snippet mode()}
	{#if room.incident.ownerKind === 'user' && !room.resolved}It asks before every change, because {room.mine
			? 'you have'
			: `${room.owner} has`} the incident.
	{:else if limits}{word('mode', limits.mode).label}. <span class="text-ink-2">{word('mode', limits.mode).means}</span>{/if}
{/snippet}

<Section title="The responder">
	{#if responder?.offAt}<p role="status">{responder.problem}</p>{/if}
	{#snippet actions()}
		{#if room.liveRun}
			<Button size="small" needs="responder" onclick={() => room.stopResponder()}>Stop it</Button>
		{:else if !room.resolved && !responder?.offAt}
			<Button size="small" needs="responder" onclick={() => room.startResponder()}>
				{run ? 'Put it back on' : 'Put it on this'}
			</Button>
		{/if}
	{/snippet}

	{#if run}
		{#if !room.resolved}<Facts facts={[{ label: 'What it may do', value: mode }]} />{/if}
		<dl class="mt-3 grid grid-cols-3 gap-x-4">
			{#each usage(run, limits) as { label, used, max, says, nearly } (label)}
				<div class="min-w-0">
					<dt class="text-sm text-ink-2">{label}</dt>
					<dd>
						<span class="figures font-semibold">{says}</span>
						{#if max !== null && !room.resolved}
							<span class="mt-1.5 block h-1.5 bg-sunken" aria-hidden="true">
								<span
									class={['block h-full', nearly ? 'bg-warn' : 'bg-ink-3']}
									style:width="{Math.min(100, max ? (used / max) * 100 : 100)}%"
								></span>
							</span>
							{#if nearly}<span class="mt-1 block text-sm text-warn-text">Nearly used up</span>{/if}
						{/if}
					</dd>
				</div>
			{/each}
		</dl>
		<p class="mt-3 text-sm text-ink-2">
			{plural(run.turns, 'turn')} with {visible(run.model)} through {engines[run.engine] ?? run.engine}, {run.inputTokens.toLocaleString()}
			tokens read and
			{run.outputTokens.toLocaleString()} written.
			{#if room.liveRun}When it reaches a limit it stops and pages someone.{/if}
			{#if session.can('admin')}<a href={resolve('responder')} class="link">Change the limits</a>{/if}
		</p>
	{:else}
		<p class="text-ink-2">The responder hasn't worked on this.</p>
	{/if}

	{#if room.room.grants.length}
		<h3 class="mt-5 mb-1 text-base">Allowed without asking, until this is resolved</h3>
		<ul class="divide-y divide-line border-y border-line">
			{#each room.room.grants as grant (grant.id)}
				<li class="flex items-start gap-3 py-2">
					<div class="min-w-0 flex-1">
						<p class="font-mono text-sm font-semibold break-all">{visible(named(grant.tool, grant.runnerId))}</p>
						{#each Object.entries(grant.args) as [name, pattern] (name)}
							<p class="text-sm break-words text-ink-2">{visible(name)} {visible(patternInWords(pattern))}</p>
						{/each}
						<p class="text-sm text-ink-2">By {names.user(grant.createdBy)}, <Time at={grant.createdAt} /></p>
					</div>
					{#if !room.resolved}
						<Button size="small" look="quiet" needs="responder" onclick={() => withdraw(grant)}>
							Take back<span class="sr-only">{' '}{grant.tool}</span>
						</Button>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}

	{#if past.length}
		<h3 class="mt-5 mb-1 text-base">Earlier on this incident</h3>
		<ul class="space-y-1">
			{#each past as earlier (earlier.id)}
				<li>
					<Status group="runStatus" value={earlier.status} />
					<span class="text-ink-2">
						<Time at={earlier.createdAt} />{lasted(earlier) ? `, after ${duration(lasted(earlier))}` : ''}
					</span>
					{#if earlier.error}<span class="block text-sm text-ink-2">{visible(earlier.error)}</span>{/if}
				</li>
			{/each}
		</ul>
	{/if}
</Section>
