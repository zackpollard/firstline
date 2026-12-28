<!--
  A tool call on one line: what ran, where, with what, and how it ended. Pressing it shows the exact
  arguments, why it was allowed, and the output. `asked` is the moment someone was asked to approve it.
-->
<script lang="ts">
	import type { RoomToolCall } from '#lib/api/index.ts';
	import { names } from '#lib/data/index.ts';
	import { duration, visible } from '#lib/format.ts';
	import { ruleThatAllowed } from '#lib/people/suggestions.ts';
	import { aftermath, ending, spoke } from '#lib/room/calls.ts';
	import { CodeBlock, Elapsed, Glyph, Status, Time, Who } from '#lib/ui/index.ts';
	import { toneMark, toneText } from '#lib/ui/tones.ts';
	import { word } from '#lib/words.ts';
	import CallOutput from './CallOutput.svelte';
	import { toolName } from './room.svelte.ts';
	import Line from './Line.svelte';
	import { argumentLine, argumentsOf } from './story.ts';

	interface Props {
		call: RoomToolCall;
		asked?: boolean;
		/** What the server wrote on the timeline about it, which has the arguments as they were sent. */
		record: string;
	}
	let { call, asked = false, record }: Props = $props();

	const acts = $derived(call.class !== 'read' && call.class !== 'platform');
	const args = $derived(argumentsOf(call.args, record));
	const summary = $derived(visible(argumentLine(call.args, record)).replaceAll('\n', ' '));
	const address = $derived(call.tool === 'read_web_page' ? args.find((arg) => arg.name === 'url')?.value : undefined);
	const running = $derived(call.status === 'running');
	/** "Ada ran it" would be wrong beside "Didn't run". */
	const did = $derived(running || call.ran === 'yes' ? 'ran' : 'tried to run');
	const status = $derived(ending(call));
	const after = $derived(asked && call.startedAt ? undefined : aftermath(call));
	/** Otherwise a person would have had to approve it, so the line says who did instead. */
	const rule = $derived(ruleThatAllowed(call));
	const took = $derived(call.startedAt && call.finishedAt ? Date.parse(call.finishedAt) - Date.parse(call.startedAt) : undefined);
	// A call that was approved keeps that as the answer to the question, however the run went.
	const decision = $derived(
		call.status === 'pending_approval' ||
			['rejected', 'expired', 'denied'].includes(call.status) ||
			(call.status === 'cancelled' && !call.decidedAt)
			? call.status
			: 'approved'
	);
</script>

{#snippet mark()}
	{#if asked}<Glyph shape={word('callStatus', decision).shape} class={toneMark[word('callStatus', decision).tone]} />
	{:else}<Glyph shape={status.shape} class={toneMark[status.tone]} />{/if}
{/snippet}

{#snippet more()}
	{#if call.reason}
		<div>
			<p class="text-sm text-ink-2">{call.actor.kind === 'user' ? 'Why' : 'Its reason, in its own words'}</p>
			<p class="whitespace-pre-line">{visible(call.reason)}</p>
		</div>
	{/if}
	{#if typeof address === 'string' && /^https?:\/\//.test(address)}
		<a class="break-all underline" href={address} target="_blank" rel="noreferrer">{address}</a>
	{/if}
	{#if args.length}
		<CodeBlock
			label="Arguments"
			title
			wrap
			copy={false}
			code={args.map(({ name, json }) => visible(`${name}: ${json}`)).join('\n')}
		/>
	{/if}
	{#if !asked && (call.output || call.finishedAt) && spoke(call)}
		<CallOutput {call} />
	{/if}
	<p class="text-sm text-ink-2">
		<Status group="toolClass" value={call.class} />
		<span class="ml-1">{call.decisionWhy ? visible(call.decisionWhy) : ''}</span>
		{#if call.grantId}It matched an approval that someone gave earlier.{/if}
		{#if call.expiresAt && call.status === 'pending_approval'}It expires <Time at={call.expiresAt} />.{/if}
	</p>
{/snippet}

<Line {mark} {more}>
	{#if asked}Asked to run{:else if call.actor.kind === 'user'}<Who actor={call.actor} />
		{did}{:else if call.actor.kind === 'token'}A connected agent {did}{/if}
	<span class={['font-mono text-[0.9em]', acts && 'font-semibold']}>{visible(toolName(call.tool))}</span>
	{#if call.runnerId}<span>on {visible(names.runner(call.runnerId))}</span>{/if}
	{#if asked}
		<span class={['ml-1 font-medium', toneText[word('callStatus', decision).tone]]}>{word('callStatus', decision).label}</span>
		{#if call.decidedVia}<span class="text-ink-2">by {names.user(call.decidedBy)} through {call.decidedVia}</span>{/if}
	{:else if running}<span class="ml-1 text-work-text">running, <Elapsed since={call.startedAt ?? call.requestedAt} /></span>
	{:else if call.status !== 'succeeded'}<span class={['ml-1 font-medium', toneText[status.tone]]}>{status.label}</span>
	{:else}<span class="sr-only">{status.label}</span>{#if took !== undefined && took >= 1000}<span
				class="figures ml-1 text-sm text-ink-3"
			>
				{duration(took)}
			</span>{/if}{/if}
	{#if rule && !asked}<span class="block text-ink-2">Allowed by the rule “{visible(rule)}”</span>{/if}
	{#if summary}<span class="line-clamp-1 font-mono text-[0.8125rem] break-all text-ink-2">{summary}</span>{/if}
	{#if after}<span class="block text-ink-2">{visible(after)}</span>{/if}
</Line>
