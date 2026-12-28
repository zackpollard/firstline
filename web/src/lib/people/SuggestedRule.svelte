<!--
  One rule that the responder or another agent would like to have, with what an admin says to it. It never waits
  for anybody, so nothing about it is orange. Everybody else reads the same, without the buttons.
-->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { tick } from 'svelte';
	import { api, ApiError, call, type SuggestedRule } from '#lib/api/index.ts';
	import { visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, CodeBlock, Field, Managed, Notice, Textarea, Time, toast } from '#lib/ui/index.ts';
	import SuggestedRuleFacts from './SuggestedRuleFacts.svelte';
	import { asConfig, day, whereInFile, whereItGoes } from './suggestions.ts';

	interface Props {
		suggestion: SuggestedRule;
		/** It's shown in the incident it came from, so that needn't be said. */
		inIncident?: boolean;
		/** Opens the form for the rule, filled in. */
		onchange: () => void;
		/** Loads the list again. Whoever answered it, it may be gone from there then. */
		onanswered: () => Promise<unknown>;
	}
	let { suggestion, inIncident = false, onchange, onanswered }: Props = $props();
	const id = $props.id();

	const admin = $derived(session.can('admin'));
	const place = $derived(suggestion.place);
	const managed = $derived(suggestion.managed);
	const client = $derived(suggestion.client);

	let declining = $state(false);
	let reason = $state('');
	/** Why the server didn't take the answer. */
	let refused = $state('');
	let article = $state<HTMLElement>();

	/** The button that was pressed to go back is gone, so the focus goes to the one that started it. */
	async function back() {
		declining = false;
		await tick();
		article?.querySelector<HTMLElement>('[data-decline]')?.focus();
	}

	async function answer(send: () => Promise<SuggestedRule>, said: (now: SuggestedRule) => string) {
		refused = '';
		let now: SuggestedRule;
		try {
			now = await send();
		} catch (error) {
			if (!(error instanceof ApiError) || error.status !== 409) throw error;
			// Somebody answered it, or the rules around it changed. What's on screen is loaded again before this is said.
			await onanswered();
			await tick();
			if (article?.isConnected) refused = error.message;
			else toast.error(error);
			return;
		}
		toast.ok(said(now));
		await onanswered();
	}
	const params = $derived({ path: { id: suggestion.id } });
	const approve = () =>
		answer(
			() => call(api.POST('/api/v1/suggested-rules/{id}/approve', { params, body: { version: suggestion.version ?? '' } })),
			(now) => `“${now.rule.name}” added as rule ${now.rule.position + 1}.`
		);
	const decline = () =>
		answer(
			() => call(api.POST('/api/v1/suggested-rules/{id}/decline', { params, body: { ...(reason.trim() && { reason }) } })),
			() => 'Declined. Everything asks as before, and this rule can’t be suggested again for 90 days.'
		);
</script>

<article bind:this={article} aria-labelledby={id}>
	<p class="text-sm text-ink-2">
		{client ? `The connected agent “${visible(client)}”` : 'The responder'} suggests “{visible(
			suggestion.rule.name
		)}”{#if !inIncident}{' '}in
			<a href={resolve(`incidents/${suggestion.incidentNumber}`)} class="link figures">#{suggestion.incidentNumber}</a>{/if}, <Time
			at={suggestion.suggestedAt}
		/>
	</p>
	<h3 {id} class="mt-1 mb-3 font-sans text-lg font-semibold wrap-anywhere">{visible(suggestion.words)}</h3>

	<SuggestedRuleFacts {suggestion}>
		{#if place && !place.problem && !managed}
			<dt>Where it goes</dt>
			<dd class="wrap-anywhere">{visible(whereItGoes(place))}</dd>
		{/if}
	</SuggestedRuleFacts>

	{#if suggestion.warnings.length}
		<Notice tone="warn" class="mt-4">
			{#each suggestion.warnings as warning (warning)}<p class="not-first:mt-1.5">{visible(warning)}</p>{/each}
		</Notice>
	{/if}

	{#if place?.problem}
		<Notice tone="warn" title="There’s no place for it now" class="mt-4">
			{visible(place.problem)}
			{#if admin && !managed}You can change it first, or change the rules.{/if}
		</Notice>
	{:else if managed}
		<div class="mt-4 space-y-2.5">
			<Managed look="notice">
				Your rules come from files, so it has to be added there. Put this under
				<code class="font-mono text-[0.9em]">policyRules</code>{#if place}, {visible(whereInFile(place))}{/if}.
			</Managed>
			<CodeBlock code={asConfig(suggestion.rule)} label="Rule for your config file" title />
		</div>
	{/if}

	{#if refused}
		<Notice tone="warn" live title="Your answer wasn’t taken" class="mt-4">
			{refused} Everything here is as it is now.
		</Notice>
	{/if}

	{#if !admin}
		<p class="mt-4 font-medium">
			Only an admin can answer this, until {day(suggestion.until)}. Until then everything asks as before.
		</p>
	{:else if declining}
		<Field
			label="Tell {client ? 'it' : 'the responder'} why"
			optional
			help={client
				? 'It reads this if it tries again. The same rule can’t be suggested for 90 days.'
				: 'It reads this, and doesn’t suggest the same rule again for 90 days.'}
			class="mt-4"
		>
			<Textarea bind:value={reason} rows={2} maxlength={500} autofocus />
		</Field>
		<div class="mt-3 flex flex-wrap gap-2.5">
			<Button look="primary" onclick={decline}>Decline it</Button>
			<Button look="quiet" onclick={() => void back()}>Back</Button>
		</div>
	{:else}
		<div class="mt-4 flex flex-wrap gap-2.5">
			{#if !managed}
				<Button look="primary" blocked={place?.problem && 'There’s no place for it in the list of rules now'} onclick={approve}>
					Approve rule
				</Button>
				<Button onclick={onchange}>Change it first</Button>
			{/if}
			<Button data-decline onclick={() => void (declining = true)}>Decline</Button>
		</div>
		<p class="mt-3 text-sm text-ink-2">
			{managed ? 'Nothing changes until it’s in a file.' : 'Nothing changes until an admin approves it.'} That’s possible until
			{day(suggestion.until)}.
		</p>
	{/if}
</article>
