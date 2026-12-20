<script lang="ts">
	import { api, call } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { raisingPages } from '#lib/room/incident.ts';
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

	const affected = $derived(
		(shared.components.data ?? []).filter((c) =>
			room.incident.components.some((part) => part.componentId === c.id && !part.recoveredAt && part.impact !== 'none')
		)
	);
	const pages = $derived(
		raisingPages(
			{
				severity: edit.values.severity,
				paging: shared.settings.data?.paging,
				responderReady: shared.overview.data?.responder.ready === true,
				affected
			},
			{ ...room.incident, severity: before },
			room.room.pages
		)
	);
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
			{#if pages}<strong class="font-semibold text-ink">{pages}</strong>{/if}
			{room.incident.severityLocked
				? 'Someone set this by hand, so Firstline and the responder leave it alone. You can still change it.'
				: "Firstline works this out from what's down. Once you set it, it stays as you set it."}
		</p>
	</Form>
</Dialog>
