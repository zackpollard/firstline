<script lang="ts">
	import { api, call } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { pagesAt, severityRank } from '#lib/room/incident.ts';
	import { Choice, Dialog, Field, Form, form, toast } from '#lib/ui/index.ts';
	import { options, word } from '#lib/words.ts';
	import { useRoom } from './room.svelte.ts';

	let { onclose }: { onclose: () => void } = $props();
	const room = useRoom();
	const before = room.incident.severity;

	const edit = form({ severity: before }, async ({ severity }) => {
		const incident = await call(api.PATCH('/api/v1/incidents/{id}', { params: { path: { id: room.id } }, body: { severity } }));
		toast.ok(`The severity is ${word('severity', severity).label.toLowerCase()} now.`);
		await room.changed(incident);
	});

	const from = $derived(shared.settings.data?.paging.onOpenSeverity);
	const pages = $derived(pagesAt(edit.values.severity, from) && severityRank[edit.values.severity] > severityRank[before]);
</script>

<Dialog open title="How bad is it?" {onclose}>
	<Form
		of={edit}
		submit="Set to {word('severity', edit.values.severity).label.toLowerCase()}"
		ondone={onclose}
		oncancel={onclose}
	>
		<Field name="severity" label="Severity" group>
			<Choice bind:value={edit.values.severity} options={options('severity')} />
		</Field>
		<p class="text-ink-2">
			{#if pages}<strong class="font-semibold text-ink">Whoever is on call is paged straight away.</strong>{/if}
			Firstline {room.incident.severityLocked
				? "won't change it by itself."
				: "works this out from what's down. Once you set it, it stays as you set it."}
		</p>
	</Form>
</Dialog>
