<script lang="ts">
	import { untrack } from 'svelte';
	import { api, ApiError, call, type Incident } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { lasting, visible } from '#lib/format.ts';
	import { Choice, Dialog, Field, Form, form, invalid, Textarea } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';

	let { others, onclose }: { others?: Incident[]; onclose: () => void } = $props();
	const room = useRoom();
	const number = room.incident.number;
	const params = { path: { id: room.id } };
	const edit = form({ into: untrack(() => others?.[0]?.number), reason: '' }, async ({ into, reason }) => {
		try {
			if (others) {
				if (!into || !others.some((i) => i.number === into)) throw invalid('into', 'Choose an open incident.');
				await call(api.POST('/api/v1/incidents/{id}/merge', { params, body: { into, reason } }));
				// The reply is the incident that stays open. Keep this room on screen.
				await room.refresh();
			} else {
				const reopened = await call(api.POST('/api/v1/incidents/{id}/separate', { params, body: { reason } }));
				await room.changed(reopened);
			}
		} catch (error) {
			if (error instanceof ApiError && error.status === 409) await room.refresh();
			throw error;
		}
	});

	const choices = $derived(
		others?.map((i) => ({
			value: i.number,
			label: `#${i.number} ${visible(i.title)}`,
			help: `Open ${lasting(i.activeSince, slowClock.now)}`
		}))
	);
	const into = $derived(others?.find((i) => i.number === edit.values.into));
</script>

<Dialog open title={others ? `Merge #${number} into…` : `Separate #${number} again?`} {onclose}>
	<Form
		of={edit}
		submit={others ? (into ? `Merge into #${into.number}` : 'Merge incidents') : 'Separate again'}
		ondone={onclose}
		oncancel={onclose}
	>
		{#if choices}
			<Field name="into" label="Which incident stays open?" group>
				{#if choices.length}
					<Choice bind:value={edit.values.into} options={choices} />
				{:else}
					<p>No other incident is open.</p>
				{/if}
			</Field>
			{#if into}
				<p>
					#{number} closes and #{into.number} goes on with its checks. Open questions and approvals of #{number} are withdrawn.
				</p>
			{/if}
		{:else}
			<p>#{number} opens again with its checks.</p>
		{/if}
		<Field name="reason" label="Reason" help="Goes in the story, for people and the responder.">
			<Textarea bind:value={edit.values.reason} rows={2} />
		</Field>
	</Form>
</Dialog>
