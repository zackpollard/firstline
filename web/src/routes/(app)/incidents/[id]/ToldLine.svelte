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
		recovery: 'that a check recovered',
		approval: 'what became of something it asked to run',
		ack: 'who acknowledged the page',
		owner: 'who has the incident',
		followup: 'to look again, as it asked earlier',
		human: 'what someone wrote',
		answer: 'the answer to its question',
		text: 'something'
	};
</script>

{#snippet mark()}<CornerDownRight class="size-[1em]" />{/snippet}
{#snippet more()}<CodeBlock code={message.body} label="Message to the responder" wrap copy={false} />{/snippet}

<Line {mark} {more}><span class="text-ink-2">Firstline told the responder {about[message.kind]}</span></Line>
