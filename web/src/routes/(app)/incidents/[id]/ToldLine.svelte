<!-- What Firstline passed on to the responder, word for word, for anyone who wonders what it knows. -->
<script lang="ts">
	import CornerDownRight from '@lucide/svelte/icons/corner-down-right';
	import type { Message } from '#lib/api/index.ts';
	import { CodeBlock } from '#lib/ui/index.ts';
	import Line from './Line.svelte';

	let { message }: { message: Message } = $props();
	const about: Record<Message['kind'], string> = {
		brief: 'what is wrong, and what it may do',
		alert: 'that a check started failing',
		merge: 'what happened in the other incident',
		recovery: 'that a check recovered or was cleared',
		approval: 'what became of something it asked to run',
		ack: 'who acknowledged the page',
		owner: 'who has the incident',
		followup: 'to look again, as it asked earlier',
		human: 'what someone wrote',
		answer: 'the answer to its question',
		note: 'something about its own work',
		text: 'something'
	};
	/** Notes are Firstline's own, and say what they're about. */
	const notes: Record<string, string> = {
		restart: 'that it was cut off, and what it had run by then',
		limits: 'how much it may still do here'
	};
	const told = $derived((message.kind === 'note' && notes[message.refId]) || about[message.kind]);
</script>

{#snippet mark()}<CornerDownRight class="size-[1em]" />{/snippet}
{#snippet more()}<CodeBlock code={message.body} label="Message to the responder" wrap copy={false} />{/snippet}

<Line {mark} {more}><span class="text-ink-2">Firstline told the responder {told}</span></Line>
