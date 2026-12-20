<!--
  Where people write. The responder acts on what it's told, and a note is only for people, so the two look
  different, keep separate texts, and say on the button what happens. Writing to the public opens a dialog.
-->
<script lang="ts">
	import Bot from '@lucide/svelte/icons/bot';
	import Globe from '@lucide/svelte/icons/globe';
	import Lock from '@lucide/svelte/icons/lock';
	import { api, call } from '#lib/api/index.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Textarea, toast } from '#lib/ui/index.ts';
	import { drafts } from './drafts.svelte.ts';
	import { useRoom } from './room.svelte.ts';

	let { onpublic, onsent }: { onpublic: () => void; onsent: () => void } = $props();
	const room = useRoom();
	const draft = drafts(room.id);

	// After the incident there's nobody to act on a message, but there's plenty to note down.
	const to = $derived(room.resolved ? 'note' : draft.to);
	const text = $derived(to === 'note' ? draft.note : draft.responder);
	let sending = $state(false);

	const hears = $derived.by(() => {
		if (to === 'note') return "For people signed in here. The responder isn't told, but it can read notes when it looks back.";
		if (!room.liveRun) return 'No responder is on this now. It gets your message once you put it on.';
		if (room.liveRun.status === 'queued') return "It's about to start, and reads this then.";
		if (room.liveRun.status === 'working') return "It's working, and reads this as soon as it can.";
		return 'This wakes it up, and it acts on what you write.';
	});

	async function send() {
		const sent = text;
		const audience = to;
		const body = sent.trim();
		if (!body || sending) return;
		sending = true;
		try {
			const params = { path: { id: room.id } };
			if (audience === 'note') await call(api.POST('/api/v1/incidents/{id}/notes', { params, body: { body } }));
			else await call(api.POST('/api/v1/incidents/{id}/messages', { params, body: { body } }));
			// What was typed while it was on its way stays.
			if (draft[audience] === sent) draft[audience] = '';
			await room.refresh();
			onsent();
		} catch (error) {
			toast.error(error);
		} finally {
			sending = false;
		}
	}

	const tab =
		'inline-flex min-h-9 items-center gap-1.5 rounded-t-md border border-b-0 border-transparent px-3 font-semibold text-ink-2 hover:text-ink pointer-coarse:min-h-11 aria-pressed:border-line-strong aria-pressed:bg-surface aria-pressed:text-ink disabled:opacity-50';
</script>

<div class="shrink-0 pt-3">
	{#if session.can('responder')}
		<div class="flex flex-wrap items-end justify-between gap-x-2">
			<div role="group" aria-label="Write to" class="flex">
				<button
					type="button"
					class={tab}
					aria-pressed={to === 'responder'}
					disabled={room.resolved}
					onclick={() => (draft.to = 'responder')}
				>
					<Bot class="size-4" />Responder
				</button>
				<button type="button" class={tab} aria-pressed={to === 'note'} onclick={() => (draft.to = 'note')}>
					<Lock class="size-4" />Note
				</button>
			</div>
			<div class="pb-1.5"><Button size="small" icon={Globe} onclick={onpublic}>Public update</Button></div>
		</div>
		<div
			class={[
				'border bg-surface p-2.5 focus-within:border-ink',
				to === 'note' ? 'border-dashed border-line-strong' : 'border-line-strong'
			]}
		>
			{#key to}
				<Textarea
					aria-label={to === 'note' ? 'Note for people signed in here' : 'Message to the responder'}
					placeholder={to === 'note' ? 'A note for the others' : 'Tell or ask the responder something'}
					rows={2}
					class="border-0! bg-transparent! px-1! outline-none!"
					bind:value={() => text, (next) => (to === 'note' ? (draft.note = next ?? '') : (draft.responder = next ?? ''))}
					onkeydown={(event) => {
						if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) void send();
					}}
				/>
			{/key}
			<div class="mt-1 flex flex-wrap items-center gap-x-3 gap-y-2">
				<Button look={to === 'note' ? 'plain' : 'primary'} disabled={!text.trim()} busy={sending} onclick={send}>
					{to === 'note' ? 'Save note' : 'Send to the responder'}
				</Button>
				<p class="min-w-0 flex-1 basis-48 text-sm text-ink-2">{hears}</p>
			</div>
		</div>
	{:else}
		<p class="border-t border-line pt-3 pb-1 text-ink-2">You can read along. Writing here needs the responder role.</p>
	{/if}
</div>
