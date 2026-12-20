<script lang="ts">
	import { api, call } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { publicTitle } from '#lib/room/public.ts';
	import { Dialog, Field, Form, form, Input, toast } from '#lib/ui/index.ts';
	import PrivateWarning, { privateIn } from '#lib/parts/PrivateWarning.svelte';
	import PublicPreview from '#lib/room/PublicPreview.svelte';
	import { useRoom } from './room.svelte.ts';

	let { onclose }: { onclose: () => void } = $props();
	const room = useRoom();
	const automatic = publicTitle({ ...room.incident, publicTitle: '' }, shared.components.data ?? []);

	const edit = form({ publicTitle: room.incident.publicTitle }, async (body) => {
		const incident = await call(api.PATCH('/api/v1/incidents/{id}', { params: { path: { id: room.id } }, body }));
		toast.ok('The public title is changed.');
		await room.changed(incident);
	});
</script>

<Dialog open title="What do outsiders read as the title?" {onclose}>
	<Form
		of={edit}
		submit={privateIn(edit.values.publicTitle).length ? 'Publish it anyway' : 'Publish title'}
		ondone={onclose}
		oncancel={onclose}
	>
		<Field name="publicTitle" label="Public title" optional help="Left empty, it says what's affected: “{automatic}”.">
			<Input bind:value={edit.values.publicTitle} placeholder={automatic} autofocus />
		</Field>
		<PrivateWarning text={edit.values.publicTitle} />
		<PublicPreview
			incident={room.incident}
			title={edit.values.publicTitle.trim()}
			text="Your latest update stays as it is."
			when=""
		/>
	</Form>
</Dialog>
