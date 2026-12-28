<!--
  What there is to know about a suggested rule: what it allows in the server's words and to the letter, what had
  to be asked for from the server's records, and what whoever suggested it says about it, which nobody checked.
-->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { Snippet } from 'svelte';
	import { api, call, type AskedCall, type SuggestedRule } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { names, resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { Time } from '#lib/ui/index.ts';
	import RuleExactly from './RuleExactly.svelte';
	import { answerTo, day, exactly, howOftenAsked, needsMore, suggester } from './suggestions.ts';

	interface Props {
		suggestion: SuggestedRule;
		/** More of the same kind, for one that waits for an answer. */
		children?: Snippet;
	}
	let { suggestion, children }: Props = $props();
	const { asked, claims } = $derived(suggestion);
	const others = $derived(asked.examples.filter((it) => !asked.needed.some((need) => need.callId === it.callId)));

	// "Run a script on nas" leaves out the script, and that's what to compare the rule with.
	const ids = $derived(needsMore(suggestion.rule) ? [...asked.needed, ...others].map((it) => it.callId).join(' ') : '');
	const lines = resource(async (signal) => {
		const found = await Promise.all(
			ids
				.split(' ')
				.filter(Boolean)
				.map(async (id) => {
					const ran = await call(api.GET('/api/v1/toolcalls/{id}', { params: { path: { id } }, signal }));
					return [id, exactly(ran)] as const;
				})
		);
		return Object.fromEntries(found);
	});
	const old = $derived(slowClock.now - Date.parse(suggestion.suggestedAt) > 24 * 3600_000);
</script>

{#snippet claim(text: string | undefined)}
	{#if text}
		<p class="border-l-3 border-line-strong pl-3 wrap-anywhere">
			<span class="text-ink-2">{visible(suggester(suggestion))} says:</span> “{visible(text)}”
		</p>
	{/if}
{/snippet}
{#snippet asking(it: AskedCall)}
	<p class="wrap-anywhere">
		{visible(it.words)}, <Time at={it.at} as="full" />{#if it.incidentNumber !== suggestion.incidentNumber}{' '}in
			<a href={resolve(`incidents/${it.incidentNumber}`)} class="link figures">#{it.incidentNumber}</a>{/if}.
		{answerTo(it, names.user)}
	</p>
	{#if lines.data?.[it.callId]}
		<pre class="mt-1 mb-1.5 font-mono text-sm wrap-anywhere whitespace-pre-wrap">{visible(lines.data[it.callId]!)}</pre>
	{/if}
{/snippet}

<RuleExactly rule={suggestion.rule} blanks={suggestion.blanks} />
<dl
	class="mt-4 grid grid-cols-1 gap-x-6 sm:grid-cols-[10.5rem_minmax(0,1fr)] sm:gap-y-3.5 [&>dd]:min-w-0 max-sm:[&>dd]:mb-3 [&>dt]:font-semibold"
>
	<dt>Needed this time</dt>
	<dd class="space-y-1.5">
		{#each asked.needed as it (it.callId)}<div>{@render asking(it)}</div>{/each}
		{@render claim(claims.needed)}
	</dd>
	{#if claims.also}
		<dt>Would also allow</dt>
		<dd>{@render claim(claims.also)}</dd>
	{/if}
	{#if claims.why}
		<dt>Why</dt>
		<dd>{@render claim(claims.why)}</dd>
	{/if}
	<dt>In the last 30 days</dt>
	<dd>
		{howOftenAsked(asked)}
		{#if old}<span class="text-ink-2">Counted on {day(suggestion.suggestedAt)}.</span>{/if}
		{#if others.length}
			<div class="mt-1.5 space-y-1 text-sm text-ink-2">
				{#each others as it (it.callId)}{@render asking(it)}{/each}
			</div>
		{/if}
	</dd>
	{@render children?.()}
</dl>
