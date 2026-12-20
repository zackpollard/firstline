<!-- How the incident ends, and what's written about it afterwards. -->
<script lang="ts">
	import NotebookPen from '@lucide/svelte/icons/notebook-pen';
	import { Button, Markdown, Section, Switch } from '#lib/ui/index.ts';
	import { drafts } from './drafts.svelte.ts';
	import Postmortem from './Postmortem.svelte';
	import { useRoom } from './room.svelte.ts';

	const room = useRoom();
	const incident = $derived(room.incident);
	const draft = drafts(room.id);
	let writing = $state(false);
</script>

{#if !room.resolved}
	<Section title="How it ends">
		<p class="max-w-prose">{room.ends}</p>
		{#if incident.automatic}
			<Switch
				checked={incident.holdResolve}
				label="Keep it open"
				help="Until someone resolves it, even when every check is fine."
				needs="responder"
				onchange={(on) => room.hold(on)}
				class="mt-4"
			/>
		{/if}
	</Section>
{/if}

<Section title="Postmortem">
	{#snippet actions()}
		<Button size="small" icon={NotebookPen} needs="responder" onclick={() => void (writing = true)}>
			{incident.postmortem || draft.postmortem ? 'Edit' : 'Write it'}
		</Button>
	{/snippet}
	{#if draft.postmortem !== undefined && draft.postmortem !== incident.postmortem}
		<p class="mb-3 font-medium text-warn-text">You have changes that aren't saved.</p>
	{/if}
	{#if incident.postmortem}
		<p class="mb-3 text-ink-2">
			{incident.postmortemPublic ? 'Anyone can read this on the status page.' : 'Only people signed in here see this.'}
		</p>
		<Markdown text={incident.postmortem} />
	{:else}
		<p class="max-w-prose text-ink-2">
			{room.resolved
				? 'Nothing is written yet. What would have made this shorter, or kept it from happening?'
				: 'For afterwards. What happened, why, and what changes because of it.'}
		</p>
	{/if}
</Section>

{#if writing}<Postmortem onclose={() => (writing = false)} />{/if}
