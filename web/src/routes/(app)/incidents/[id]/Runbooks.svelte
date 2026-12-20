<!-- What someone wrote down for a night like this. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { Runbook } from '#lib/api/index.ts';
	import { withoutTitle } from '#lib/config/runbooks.ts';
	import { Button, Markdown, Section, Sheet } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';

	const room = useRoom();
	let reading = $state.raw<Runbook>();
</script>

<Section title="Runbooks for this" help="The responder has them too.">
	<ul class="divide-y divide-line border-y border-line">
		{#each room.detail.runbooks as book (book.id)}
			<li>
				<button
					type="button"
					class="min-h-11 w-full py-2 text-left font-semibold hover:bg-hover"
					onclick={() => (reading = book)}
				>
					{book.title}
				</button>
			</li>
		{/each}
	</ul>
</Section>

{#if reading}
	<Sheet open title={reading.title} onclose={() => (reading = undefined)}>
		<Markdown text={withoutTitle(reading.body, reading.title)} />
		<div class="mt-8"><Button href={resolve(`runbooks/${reading.id}`)}>Open it on its own page</Button></div>
	</Sheet>
{/if}
