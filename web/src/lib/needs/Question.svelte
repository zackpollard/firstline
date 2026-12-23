<!-- One question from the responder. Suggested answers fill in the reply; nothing is sent by one tap. -->
<script lang="ts">
	import { api, call, type Question } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { Button, Field, Markdown, Textarea, Time, toast } from '#lib/ui/index.ts';

	let { question, onanswered }: { question: Question; onanswered?: () => void } = $props();
	let answer = $state('');

	async function send() {
		await call(
			api.POST('/api/v1/questions/{id}/answer', { params: { path: { id: question.id } }, body: { answer: answer.trim() } })
		);
		toast.ok('Answer sent to the responder.');
		onanswered?.();
		await shared.waiting.refresh();
	}
</script>

<article aria-label="Question from the responder">
	<p class="text-ink-2">The responder asks, <Time at={question.createdAt} /></p>
	{#if question.pageAt}
		<p class="text-ink-2">
			Nobody is paged for it before <Time at={question.pageAt} as="clock" />, and not at all if every check has recovered by then.
		</p>
	{/if}
	<Markdown text={question.body} class="mt-1.5 text-lg" />
	{#if question.options.length}
		<div class="mt-3 flex flex-wrap gap-2" role="group" aria-label="Suggested answers">
			{#each question.options as option (option)}
				<button
					type="button"
					aria-pressed={answer === option}
					onclick={() => (answer = option)}
					class="min-h-9 rounded-md border border-line-strong bg-surface px-3 py-1.5 text-left hover:bg-hover aria-pressed:border-ink aria-pressed:bg-ink aria-pressed:text-ground pointer-coarse:min-h-11"
				>
					{option}
				</button>
			{/each}
		</div>
	{/if}
	<Field label="Your answer" class="mt-4"><Textarea bind:value={answer} rows={2} /></Field>
	<div class="mt-3">
		<Button look={question.quiet ? 'primary' : 'call'} needs="responder" disabled={!answer.trim()} onclick={send}>
			Send answer
		</Button>
	</div>
</article>
