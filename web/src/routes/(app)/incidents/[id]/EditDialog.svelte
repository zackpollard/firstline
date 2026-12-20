<script lang="ts">
	import { api, call } from '#lib/api/index.ts';
	import { Dialog, Field, Form, form, Input, Textarea, toast } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';

	let { onclose }: { onclose: () => void } = $props();
	const room = useRoom();
	const { title, summary, automatic } = room.incident;
	const named = $derived(room.incident.titleLocked);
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
		<Field
			name="title"
			label="Title"
			help={!automatic
				? undefined
				: named
					? 'Someone wrote this, so it stays as it is even if the cause turns out to be another.'
					: 'Firstline names it after the likely cause and keeps that up to date. Once you change it, it stays as you wrote it.'}
		>
			<Input bind:value={edit.values.title} autofocus />
		</Field>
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
