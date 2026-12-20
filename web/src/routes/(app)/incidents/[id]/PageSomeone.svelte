<!-- Pages whoever is on call, and says beforehand who that is. -->
<script lang="ts">
	import { api, call } from '#lib/api/index.ts';
	import { names, resource } from '#lib/data/index.ts';
	import { whoHears } from '#lib/room/oncall.ts';
	import { Checkbox, Dialog, Field, Form, form, Textarea, toast } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';

	let { onclose }: { onclose: () => void } = $props();
	const room = useRoom();
	const onCall = resource((signal) => call(api.GET('/api/v1/oncall', { signal })));
	const live = $derived(room.page && room.page.status !== 'exhausted' ? room.page : undefined);

	const page = form({ text: '', urgent: false }, async (body) => {
		const sent = await call(api.POST('/api/v1/incidents/{id}/page', { params: { path: { id: room.id } }, body }));
		toast.ok(sent.status === 'held' ? 'The page waits until someone is in working hours.' : 'Paging whoever is on call.');
		await room.refresh();
	});
</script>

<Dialog open title="Page someone" {onclose}>
	<Form of={page} submit={live ? 'Add to the page' : 'Send page'} ondone={onclose} oncancel={onclose}>
		<Field name="text" label="What do they need to know?" help="They read this on their phone, maybe half asleep.">
			<Textarea bind:value={page.values.text} rows={3} autofocus />
		</Field>
		<Checkbox bind:checked={page.values.urgent} label="Urgent: page people outside their working hours too" />
		<p aria-live="polite">
			{#if live && !(page.values.urgent && live.urgency !== 'urgent')}
				A page is already out. This adds your message to it, and the paging goes on as it was.
			{:else if onCall.data}
				{whoHears(onCall.data, names.user, page.values.urgent)}
			{:else if onCall.error}Who is on call couldn't be loaded.{/if}
		</p>
	</Form>
</Dialog>
