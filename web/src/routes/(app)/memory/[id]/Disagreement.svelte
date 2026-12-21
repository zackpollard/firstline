<!-- Two memories that contradict each other, and a way to keep the one this page is about. -->
<script lang="ts">
	import { tick } from 'svelte';
	import { api, ApiError, call, type Memory } from '#lib/api/index.ts';
	import { author, relationName } from '#lib/config/memory.ts';
	import { Reading } from '#lib/config/reading.svelte.ts';
	import { names, refreshMemories } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import Target from '#lib/parts/MemoryTarget.svelte';
	import { Button, confirm, focusIfLost, Notice, Time, toast } from '#lib/ui/index.ts';

	interface Props {
		memory: Memory;
		other: Memory;
		/** Whether the other one made the link. */
		incoming: boolean;
		refresh: () => Promise<void>;
	}
	let { memory, other, incoming, refresh }: Props = $props();
	const reading = new Reading(() => memory);
	const against = new Reading(() => other);

	const reload = () => Promise.all([refreshMemories(), refresh()]);

	async function keep() {
		// Both as they were read. The server refuses either one that has changed by the time this is confirmed.
		let kept = reading.take();
		const retired = against.take();
		const title = visible(retired.title);
		const done = await confirm({
			title: `Keep “${visible(kept.title)}”?`,
			effects: [
				kept.confirmedAt ? 'It stays confirmed.' : 'It is confirmed in your name.',
				`“${title}” is retired, so the responder stops using it. That can't be undone.`
			],
			action: 'Keep this one',
			danger: true,
			run: async () => {
				const act = (action: 'confirm' | 'retire', { id, version }: Memory) =>
					call(api.POST(`/api/v1/memories/{id}/${action}`, { params: { path: { id } }, body: { version } }));
				try {
					if (reading.changed || (!kept.confirmedAt && against.changed)) throw new ApiError(409, 'changed');
					// Confirmed first, so that a failure halfway never leaves neither.
					if (!kept.confirmedAt) kept = await act('confirm', kept);
					await act('retire', retired);
				} catch (error) {
					await reload();
					if (!(error instanceof ApiError && error.status === 409)) throw error;
					throw new ApiError(
						409,
						kept.confirmedAt && !reading.changed
							? `This one is confirmed, but “${title}” changed meanwhile, so this didn't retire it. Cancel, and read it again.`
							: 'One of the two changed meanwhile. Cancel, and read them again.'
					);
				}
			}
		});
		if (!done) return;
		toast.ok(`Kept this one. “${title}” is retired.`);
		// Not before the dialog is gone: this takes the notice away, and with it the button that gets the focus back.
		await reload();
		await tick();
		focusIfLost(() => document.querySelector<HTMLElement>('main h1'));
	}
</script>

<Notice tone="warn" class="mb-5" title="These memories disagree">
	{relationName('contradicts', incoming)}
	<Target id={other.id} />
	<p class="mt-1 max-w-prose whitespace-pre-wrap text-ink">{visible(other.body)}</p>
	<p class="mt-1 text-sm">
		{#if other.confirmedAt}Confirmed by {names.user(other.confirmedBy?.id ?? '')} <Time at={other.confirmedAt} />{:else}Written by
			{author(other)}
			<Time at={other.writtenAt} />, not confirmed yet{/if}
	</p>
	{#if reading.changed || against.changed}<p class="mt-1 text-sm text-warn-text">Changed while you were reading</p>{/if}
	{#snippet actions()}
		<Button needs="responder" size="small" onclick={keep}>Keep this one and retire the other</Button>
	{/snippet}
</Notice>
