<!--
  Says what the incident does to one component, or to one more. What's set here is a floor under what the
  checks say: they can make it worse, and never better. So it's cleared by hand too.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type IncidentComponent } from '#lib/api/index.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { Choice, Dialog, Field, Form, form, invalid, Notice, Picker, toast } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';

	interface Props {
		/** The component to change. Without one, someone chooses which to add. */
		part?: IncidentComponent | undefined;
		onclose: () => void;
	}
	let { part, onclose }: Props = $props();
	const room = useRoom();

	type Impact = IncidentComponent['impact'];
	const now = untrack(() => part);
	const edit = form(
		{
			componentId: now?.componentId ?? (null as string | null),
			impact: (now ? (now.manualImpact ?? 'none') : 'outage') as Impact
		},
		async ({ componentId, impact }) => {
			if (!componentId) throw invalid('componentId', 'Choose a component.');
			const incident = await call(
				api.PUT('/api/v1/incidents/{id}/components/{componentId}', {
					params: { path: { id: room.id, componentId } },
					body: { impact }
				})
			);
			const name = names.component(componentId);
			// The checks may say it's worse than what was set, so this says what it came to.
			const counts = incident.components.find((c) => c.componentId === componentId)?.impact ?? 'none';
			toast.ok(
				{ none: `${name} counts as fine.`, degraded: `${name} counts as degraded.`, outage: `${name} counts as down.` }[counts]
			);
			await Promise.all([room.changed(incident), shared.components.refresh()]);
		}
	);

	const taken = $derived(new Set(room.incident.components.map((c) => c.componentId)));
	const others = $derived(
		(shared.components.data ?? [])
			.filter((c) => !taken.has(c.id))
			.map((c) => ({ value: c.id, label: c.name, help: c.public ? 'On the status page' : 'Internal' }))
	);
	const shows = $derived(shared.components.data?.find((c) => c.id === edit.values.componentId)?.public && room.incident.public);

	// What the checks say can change while this is open.
	const checks = $derived(
		now ? (room.incident.components.find((c) => c.componentId === now.componentId)?.checkImpact ?? 'none') : 'none'
	);
	const theySay = $derived({ none: "that it's fine", degraded: "that it's degraded", outage: "that it's down" }[checks]);
	const chosen = $derived(edit.values.impact);
	const outvoted = $derived(checks === 'outage' && chosen === 'degraded');
</script>

<Dialog open title={part ? `How is ${names.component(part.componentId)}?` : 'Add a component'} {onclose}>
	<Form of={edit} submit={part ? 'Save' : 'Add component'} ondone={onclose} oncancel={onclose}>
		{#if !part}
			<Field name="componentId" label="Component"><Picker bind:value={edit.values.componentId} options={others} /></Field>
		{/if}
		<Field name="impact" label={part ? 'Who decides?' : 'How is it?'} group>
			<Choice
				bind:value={edit.values.impact}
				options={[
					...(part ? [{ value: 'none' as const, label: 'Its checks', help: `Right now they say ${theySay}.` }] : []),
					{ value: 'outage', label: part ? "You: it's down" : 'Down', help: "People can't use it." },
					{ value: 'degraded', label: part ? "You: it's degraded" : 'Degraded', help: 'It works, but slowly or only in part.' }
				]}
			/>
		</Field>
		{#if outvoted}
			<Notice tone="warn">
				Its checks say that it's down, and the worse of the two counts. So it stays down until they recover.
			</Notice>
		{:else if part && checks !== 'none' && chosen === 'none'}
			<p class="text-ink-2">If the checks are wrong, mute them under Signals, or say so when you resolve the incident.</p>
		{/if}
		{#if chosen !== 'none'}
			<p>
				No check can undo this.
				{#if room.incident.automatic}
					<strong class="font-semibold">The incident stays open until you set it back to “Its checks”</strong>, or until someone
					resolves it.
				{:else}
					It counts until you set it back, or until someone resolves the incident.
				{/if}
			</p>
		{/if}
		{#if shows}<p class="text-ink-2">Outsiders see the result on the status page at once.</p>{/if}
	</Form>
</Dialog>
