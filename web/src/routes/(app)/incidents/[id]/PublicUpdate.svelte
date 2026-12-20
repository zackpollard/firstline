<!--
  Writes to people outside. It's a dialog of its own with a preview, and not another mode of the composer,
  so nobody publishes something they meant for the responder.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import Globe from '@lucide/svelte/icons/globe';
	import { api, ApiError, call, type Incident, type Update } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { compareTimes, plural, relativeTime } from '#lib/format.ts';
	import { Button, Dialog, Field, Form, form, Notice, Select, Textarea, toast } from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';
	import { drafts } from './drafts.svelte.ts';
	import PrivateWarning, { publishes } from '#lib/parts/PrivateWarning.svelte';
	import PublicPreview from '#lib/room/PublicPreview.svelte';
	import { useRoom } from './room.svelte.ts';

	interface Props {
		/** An update to correct, instead of writing a new one. */
		update?: Update | undefined;
		onclose: () => void;
	}
	let { update, onclose }: Props = $props();
	const room = useRoom();
	const draft = drafts(room.id);

	type Moves = 'investigating' | 'identified' | 'monitoring';
	const edit = form({ body: untrack(() => update?.body) ?? draft.public, status: '' as Moves | '' }, async ({ body, status }) => {
		if (update) {
			await call(api.PATCH('/api/v1/updates/{id}', { params: { path: { id: update.id } }, body: { body } }));
			toast.ok('The update is corrected on the status page.');
		} else {
			const params = { path: { id: room.id } };
			if (status) await call(api.POST('/api/v1/incidents/{id}/status', { params, body: { status, update: body } }));
			else await call(api.POST('/api/v1/incidents/{id}/updates', { params, body: { body } }));
			toast.ok('Your update is on the status page.');
			if (draft.public === body) draft.public = '';
		}
		await room.refresh();
	});
	// What's typed survives closing the dialog, but stays apart from what's written to the responder.
	function typed(text: string | undefined = '') {
		edit.values.body = text;
		if (!update) draft.public = text;
	}

	const moves = (['investigating', 'identified', 'monitoring'] as const).filter((s) => s !== room.incident.status);
	const choices = [
		{ value: '' as const, label: `Keep ${word('incidentStatus', room.incident.status).label.toLowerCase()}` },
		...moves.map((value) => ({ value, label: `Move to ${word('incidentStatus', value).label.toLowerCase()}` }))
	];
	const subscribers = $derived(shared.settings.data?.statusPage.subscriptions);

	const newest = $derived(room.detail.updates.toSorted((a, b) => compareTimes(b.createdAt, a.createdAt))[0]);
	/** An incident that was public before still has what was posted then. Its postmortem stays internal. */
	const again = $derived(room.detail.updates.length ? plural(room.detail.updates.length, 'update') : '');

	async function makePublic() {
		const incident = await call(
			api.PATCH('/api/v1/incidents/{id}', { params: { path: { id: room.id } }, body: { public: true } })
		).catch((error: unknown) => {
			// It may have been written before one of its words was put on the list.
			const title = error instanceof ApiError && error.fields['publicTitle'];
			throw title ? new ApiError(error.status, `The public title is in the way. ${title} Change that first.`) : error;
		});
		toast.ok('The incident is on the status page now.');
		await room.changed(incident);
	}
	const previewed = $derived<Incident['status']>(
		edit.values.status || (update?.status as Incident['status']) || room.incident.status
	);
</script>

<Dialog
	open
	size="wide"
	title={update ? 'Correct a public update' : 'Post a public update'}
	description={room.incident.public
		? `Everyone who opens your status page can read this${subscribers && !update ? ', and subscribers are sent it' : ''}.`
		: 'Nobody outside can see this incident, so there is nowhere to post an update yet.'}
	{onclose}
>
	{#if room.incident.public}
		<Form
			of={edit}
			submit={publishes(edit.values.body, update ? 'Publish the correction' : 'Publish to everyone')}
			ondone={onclose}
			oncancel={onclose}
		>
			<div class="grid grid-cols-1 items-start gap-x-8 gap-y-5 md:grid-cols-2">
				<div class="flex min-w-0 flex-col gap-5">
					<Field
						name="body"
						label="What people should know"
						help="What doesn't work, whether their things are safe, and when to look again. Markdown works."
					>
						<Textarea bind:value={() => edit.values.body, typed} rows={5} autofocus />
					</Field>
					{#if !update && !room.resolved}
						<Field name="status" label="Status"><Select bind:value={edit.values.status} options={choices} /></Field>
					{/if}
					<PrivateWarning text={edit.values.body} />
				</div>
				<PublicPreview
					incident={room.incident}
					text={edit.values.body}
					status={previewed}
					when={update ? `${relativeTime(update.createdAt)}, edited` : 'just now'}
				/>
			</div>
		</Form>
	{:else}
		<p class="max-w-prose">
			Making it public shows its public title, its status and the updates you post from then on. Notes, the conversation and what
			the responder did stay internal.
		</p>
		{#if again}
			<Notice tone="warn" title="What was public before becomes public again" class="mt-4">
				{again}.{room.incident.postmortem ? ' The postmortem stays internal until you publish it.' : ''}
			</Notice>
		{/if}
		<div class="mt-5 max-w-md">
			<PublicPreview
				incident={room.incident}
				text={newest?.body ?? ''}
				when={newest ? relativeTime(newest.createdAt) : undefined}
				status={newest?.status as Incident['status'] | undefined}
			/>
		</div>
		<div class="mt-6 flex flex-wrap gap-2.5">
			<Button look="primary" icon={Globe} needs="responder" onclick={makePublic}>Make it public</Button>
			<Button look="quiet" onclick={onclose}>Keep it internal</Button>
		</div>
	{/if}
</Dialog>
