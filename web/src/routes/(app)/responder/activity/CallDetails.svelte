<!-- Everything that was recorded about one action: what ran, why it was let through, and what came back. -->
<script lang="ts">
	import type { ToolCall } from '#lib/api/index.ts';
	import { names } from '#lib/data/index.ts';
	import { duration, exactValue, visible } from '#lib/format.ts';
	import CallStatus from '#lib/parts/CallStatus.svelte';
	import { aftermath, didRun, spoke } from '#lib/room/calls.ts';
	import { Facts, LogBlock, Status, Time, Who } from '#lib/ui/index.ts';

	let { call }: { call: ToolCall } = $props();

	const args = $derived(typeof call.args === 'object' && call.args !== null ? Object.entries(call.args) : []);
	const took = $derived(call.startedAt && call.finishedAt ? Date.parse(call.finishedAt) - Date.parse(call.startedAt) : undefined);
</script>

{#snippet status()}
	<CallStatus {call} />
	{#if aftermath(call)}<span class="block text-ink-2">{visible(aftermath(call)!)}</span>{/if}
{/snippet}
{#snippet by()}<Who actor={call.actor} />{/snippet}
{#snippet kind()}<Status group="toolClass" value={call.class} />{/snippet}
{#snippet asked()}<Time at={call.requestedAt} as="full" />{/snippet}
{#snippet decided()}
	{names.user(call.decidedBy)}{#if call.decidedAt}, <Time at={call.decidedAt} as="full" />{/if}
{/snippet}

<Facts
	facts={[
		{ label: 'Result', value: status },
		{ label: 'Ran', value: didRun(call) },
		{ label: 'By', value: by },
		!!call.runnerId && { label: 'On', value: names.runner(call.runnerId) },
		{ label: 'Kind', value: kind },
		{ label: 'Asked', value: asked },
		!!call.decidedBy && { label: 'Decided by', value: decided },
		took !== undefined && { label: 'Took', value: took < 1000 ? 'under a second' : duration(took) }
	]}
/>

<h3 class="mt-7 text-lg">With</h3>
{#if args.length}
	<dl class="mt-1.5 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 rounded-md bg-sunken p-3.5 font-mono text-sm">
		{#each args as [name, value] (name)}
			<dt class="text-ink-2">{visible(name)}</dt>
			<dd class="break-all whitespace-pre-wrap">{exactValue(value)}</dd>
		{/each}
	</dl>
{:else}<p class="text-ink-2">No arguments.</p>{/if}

{#if call.reason}
	<h3 class="mt-7 text-lg">{call.actor.kind === 'user' ? 'Why' : 'Its reason, in its own words'}</h3>
	<p class="mt-1.5 border-l-3 border-line-strong pl-3 whitespace-pre-line">{visible(call.reason)}</p>
{/if}
{#if call.decisionWhy}
	<h3 class="mt-7 text-lg">What the rules said</h3>
	<p class="mt-1.5"><Status group="effect" value={call.decision} /></p>
	<p class="text-ink-2">{visible(call.decisionWhy)}</p>
{/if}

<h3 class="mt-7 mb-2 text-lg">What came back</h3>
{#if !spoke(call)}<p class="text-ink-2">{call.finishedAt ? "Nothing, because it didn't run." : 'Nothing yet.'}</p>
{:else if call.output}
	<LogBlock text={call.output} label="Output of {call.tool}" lines={30} error={call.isError} />
{:else if call.finishedAt && call.startedAt}<p class="text-ink-2">Nothing, or the output is old enough that it was cleared.</p>
{:else}<p class="text-ink-2">Nothing yet.</p>{/if}
