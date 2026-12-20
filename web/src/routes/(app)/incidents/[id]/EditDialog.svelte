<script lang="ts">
	import { api, call } from '#lib/api/index.ts';
	import { Dialog, Field, Form, form, Input, Textarea, toast } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';

	let { onclose }: { onclose: () => void } = $props();
	const room = useRoom();
	const { title, summary } = room.incident;
	const edit = form({ title, summary }, async (values) => {
		// Only what was changed here, so a summary that the responder wrote in the meantime isn't put back.
		const body = {
			...(values.title !== title && { title: values.title }),
			...(values.summary !== summary && { summary: values.summary })
		};
		if (!Object.keys(body).length) return;
		const incident = await call(api.PATCH('/api/v1/incidents/{id}', { params: { path: { id: room.id } }, body }));
		toast.ok('Saved.');
		await room.changed(incident);
	});
</script>

<Dialog open title="Title and summary" description="For people signed in here. Outsiders see the public title instead." {onclose}>
	<Form of={edit} submit="Save" ondone={onclose} oncancel={onclose}>
		<Field name="title" label="Title"><Input bind:value={edit.values.title} autofocus /></Field>
		<Field
			name="summary"
			label="Summary"
			optional
			help="What's going on, for someone who has just woken up. The responder keeps this up to date too."
		>
			<Textarea bind:value={edit.values.summary} rows={4} />
		</Field>
	</Form>
</Dialog>
