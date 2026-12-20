<script lang="ts">
	import { api, call } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { Dialog, Field, Form, form, Textarea, toast } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';

	let { onclose }: { onclose: () => void } = $props();
	const room = useRoom();
	const reopen = form({ body: '' }, async (body) => {
		const incident = await call(api.POST('/api/v1/incidents/{id}/reopen', { params: { path: { id: room.id } }, body }));
		toast.ok(`#${incident.number} is open again.`);
		await room.changed(incident);
	});
	const effects = $derived([
		...(room.incident.public ? ["The status page shows it as an open problem again, and says that you're looking into it."] : []),
		...(shared.overview.data?.responder.ready ? ['The responder may start on it, as it does with a new incident.'] : []),
		'People can be paged about it.'
	]);
</script>

<Dialog open title="Reopen #{room.incident.number}?" {onclose}>
	<Form of={reopen} submit="Reopen incident" ondone={onclose} oncancel={onclose}>
		<ul class="list-[square] space-y-1 pl-5 marker:text-ink-3">
			{#each effects as effect (effect)}<li>{effect}</li>{/each}
		</ul>
		<Field name="body" label="What came back" help="Goes in the story, for people and the responder.">
			<Textarea bind:value={reopen.values.body} rows={2} autofocus />
		</Field>
	</Form>
</Dialog>
