<!-- What the responder tried here and whether it helped, what it learned, and what it would still like to know. -->
<script lang="ts">
	import { api, call, explain, type Attempt } from '#lib/api/index.ts';
	import Question from '#lib/needs/Question.svelte';
	import SuggestedRules from '#lib/people/SuggestedRules.svelte';
	import { open } from '#lib/people/suggestions.ts';
	import { session } from '#lib/session.svelte.ts';
	import { CodeBlock, Section, Select, Time } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';

	const room = useRoom();
	/** Nothing waits for these, but somebody can still say something to them. */
	const waits = $derived(room.wondering.length > 0 || open(room.room.suggestions).length > 0);
	const outcomes = (['helped', "didn't help", 'unclear'] as const).map((value) => ({ value, label: value }));
	let error = $state('');

	async function correct(attempt: Attempt, select: HTMLSelectElement) {
		const outcome = outcomes.find((o) => o.value === select.value)!.value;
		try {
			await call(api.PUT('/api/v1/toolcalls/{id}/outcome', { params: { path: { id: attempt.callId } }, body: { outcome } }));
			error = '';
			await room.refresh();
		} catch (problem) {
			select.value = attempt.outcome;
			error = explain(problem);
		}
	}
</script>

{#if room.room.attempts?.length}
	<Section title="What was tried">
		{#each room.room.attempts as attempt (attempt.callId)}
			<div class="mb-4 wrap-anywhere">
				<p class="font-semibold">{attempt.action}</p>
				{#if attempt.script}
					<CodeBlock code={attempt.script} label="Script" wrap copy={false} class="my-1.5" />
				{/if}
				<p><Time at={attempt.at} /> · {attempt.outcome}</p>
				<p class="text-sm text-ink-2">{attempt.reason}</p>
				{#if !room.incident.mergedInto && session.can('responder')}
					<label class="mt-2 flex flex-wrap items-center gap-2 text-sm">
						Correct outcome
						<Select
							label="Correct outcome of {attempt.action}"
							class="w-44"
							value={attempt.outcome}
							options={outcomes}
							onchange={(event) => correct(attempt, event.currentTarget)}
						/>
					</label>
				{/if}
			</div>
		{/each}
		{#if error}<p role="alert" class="text-bad-text">{error}</p>{/if}
	</Section>
{/if}
{#if room.room.lesson}
	<Section title="What it learned"><p class="wrap-anywhere whitespace-pre-line">{room.room.lesson}</p></Section>
{/if}

{#if !room.incident.mergedInto && (room.wondering.length || room.room.suggestions.length)}
	<!-- The router can reach the fragment before the room has loaded. -->
	<div
		id="later"
		class="scroll-mt-24"
		{@attach (node) => {
			if (location.hash === '#later') node.scrollIntoView({ block: 'start' });
		}}
	>
		<Section
			title={waits ? 'When you have time' : 'Suggested rules'}
			{...room.wondering.length && { help: 'Your answer helps the responder next time.' }}
		>
			{#if room.wondering.length}
				<div class={['space-y-6', room.room.suggestions.length && 'mb-6']}>
					{#each room.wondering as question (question.id)}
						<Question {question} onanswered={() => void room.refresh()} />
					{/each}
				</div>
			{/if}
			<SuggestedRules
				inIncident
				list={room.room.suggestions}
				heading={() => document.querySelector('h1')}
				onanswered={() => room.refresh()}
			/>
		</Section>
	</div>
{/if}
