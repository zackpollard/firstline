<!-- Writes down what happened and what changes because of it, with the text as it will read beside it. -->
<script lang="ts">
	import { api, ApiError, call } from '#lib/api/index.ts';
	import { Button, Checkbox, confirm, Dialog, Field, Form, form, Markdown, Notice, Textarea, toast } from '#lib/ui/index.ts';
	import { drafts } from './drafts.svelte.ts';
	import { outline } from './postmortem.ts';
	import PrivateWarning from '#lib/parts/PrivateWarning.svelte';
	import { useRoom } from './room.svelte.ts';

	let { onclose }: { onclose: () => void } = $props();
	const room = useRoom();
	const draft = drafts(room.id);
	const { postmortem, postmortemPublic } = room.incident;
	const published = $derived(room.incident.postmortemPublic);
	// Only a public incident can have a public postmortem, and that can change while this is open.
	const visible = $derived(room.incident.public);
	const unsaved = draft.postmortem !== undefined && draft.postmortem !== postmortem;

	const edit = form({ body: draft.postmortem ?? postmortem, public: postmortemPublic }, async (values) => {
		const body = { ...values, public: values.public && visible };
		const incident = await call(api.PUT('/api/v1/incidents/{id}/postmortem', { params: { path: { id: room.id } }, body })).catch(
			(error: unknown) => {
				throw error instanceof ApiError ? error.withFields((field) => (field === 'postmortem' ? 'body' : field)) : error;
			}
		);
		if (draft.postmortem === body.body) draft.postmortem = undefined;
		toast.ok(body.public ? 'Saved, and on the status page.' : 'Saved.');
		await room.changed(incident);
	});
	// Making the incident internal takes back the yes to publishing this, and so does someone who unpublishes
	// it. Otherwise what's written here while it was internal would go out with the next save.
	let wasPublished = postmortemPublic;
	$effect(() => {
		if (!visible || (wasPublished && !published)) edit.values.public = false;
		wasPublished = published;
	});
	function typed(text: string | undefined = '') {
		edit.values.body = text;
		draft.postmortem = text;
	}

	const fromStory = () => typed(outline(room.incident, room.story ?? []));
	const forget = () =>
		confirm({
			title: 'Throw away your changes?',
			body: 'The postmortem goes back to what was last saved.',
			action: 'Throw away',
			danger: true,
			run: async () => {
				draft.postmortem = undefined;
				edit.reset({ body: postmortem, public: postmortemPublic });
			}
		});
</script>

<Dialog
	open
	size="wide"
	title="Postmortem of #{room.incident.number}"
	description="What happened, why, and what changes so it doesn't happen again. Not who to blame."
	{onclose}
>
	<Form
		of={edit}
		submit={edit.values.public && visible ? (published ? 'Save and publish changes' : 'Save and publish') : 'Save'}
		ondone={onclose}
	>
		{#if unsaved && edit.values.body === draft.postmortem}
			<Notice tone="idle">
				This is what you were writing. It isn't saved yet.
				{#snippet actions()}<Button size="small" onclick={forget}>Throw it away</Button>{/snippet}
			</Notice>
		{/if}
		{#if !edit.values.body.trim()}
			<Notice title="Nothing written yet">
				Start with the times and facts that are in the story already, and fill in the rest.
				{#snippet actions()}<Button size="small" onclick={fromStory}>Start from the story</Button>{/snippet}
			</Notice>
		{/if}
		<div class="grid grid-cols-1 items-start gap-x-8 gap-y-5 md:grid-cols-2">
			<Field name="body" label="Text" help="Markdown works. Closing this keeps what you wrote until the page is reloaded.">
				<Textarea rows={14} bind:value={() => edit.values.body, typed} />
			</Field>
			<div class="min-w-0 max-md:hidden">
				<p class="mb-1.5 font-semibold">How it reads</p>
				<div class="max-h-[60dvh] overflow-y-auto border border-line bg-surface px-4 py-3">
					{#if edit.values.body.trim()}<Markdown text={edit.values.body} />{:else}<p class="text-ink-3">Nothing yet.</p>{/if}
				</div>
			</div>
		</div>
		<Checkbox
			bind:checked={() => edit.values.public && visible, (on) => (edit.values.public = on)}
			disabled={!visible}
			label="Show it on the status page"
			help={visible
				? 'Anyone can read it, under this incident.'
				: 'This incident is internal, so its postmortem is too. Make the incident public first.'}
		/>
		{#if edit.values.public && visible}<PrivateWarning text={edit.values.body} />{/if}
		{#snippet actions()}
			<Button look="quiet" onclick={onclose}>{edit.dirty || unsaved ? 'Finish later' : 'Close'}</Button>
		{/snippet}
	</Form>
</Dialog>
