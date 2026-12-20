<!-- Says what the incident does to one component, or to one more. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type IncidentComponent } from '#lib/api/index.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { Choice, Dialog, Field, Form, form, invalid, Picker, toast } from '#lib/ui/index.ts';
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
			impact: (now?.recoveredAt ? 'none' : (now?.impact ?? 'outage')) as Impact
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
			toast.ok(
				{ none: `${name} is marked as fine.`, degraded: `${name} is marked as degraded.`, outage: `${name} is marked as down.` }[
					impact
				]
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
</script>

<Dialog open title={part ? `What happens to ${names.component(part.componentId)}?` : 'Add a component'} {onclose}>
	<Form of={edit} submit={part ? 'Save' : 'Add component'} ondone={onclose} oncancel={onclose}>
		{#if !part}
			<Field name="componentId" label="Component"><Picker bind:value={edit.values.componentId} options={others} /></Field>
		{/if}
		<Field name="impact" label="How is it?" group>
			<Choice
				bind:value={edit.values.impact}
				options={[
					{ value: 'outage', label: 'Down', help: "People can't use it." },
					{ value: 'degraded', label: 'Degraded', help: 'It works, but slowly or only in part.' },
					...(part ? [{ value: 'none' as const, label: 'Fine', help: "This incident doesn't affect it, or not any more." }] : [])
				]}
			/>
		</Field>
		<p class="text-ink-2">
			{#if shows}Outsiders see this on the status page at once.{/if}
			What you set counts until the incident ends, or until a check of its own reports something worse.
		</p>
	</Form>
</Dialog>
