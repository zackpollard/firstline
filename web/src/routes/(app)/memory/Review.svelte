<script lang="ts">
	import { tick } from 'svelte';
	import { api, call, type Memory } from '#lib/api/index.ts';
	import { Reading } from '#lib/config/reading.svelte.ts';
	import { refreshMemories } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { Button, toast, focusIfLost } from '#lib/ui/index.ts';
	let {
		memory,
		size = 'small',
		refresh
	}: { memory: Memory; size?: 'small' | 'normal'; refresh?: () => Promise<void> } = $props();
	const reading = new Reading(() => memory);
	async function change(action: 'confirm' | 'retire') {
		const { id, version } = reading.take();
		try {
			await call(api.POST(`/api/v1/memories/{id}/${action}`, { params: { path: { id } }, body: { version } }));
			toast.ok(action === 'confirm' ? 'Memory confirmed.' : 'Memory retired.');
		} finally {
			await Promise.all([refreshMemories(), refresh?.()]);
			await tick();
			focusIfLost(
				() => document.querySelector<HTMLElement>('[data-review] button') ?? document.querySelector<HTMLElement>('main h1')
			);
		}
	}
</script>

<span class="flex flex-wrap items-center gap-2" data-review>
	{#if reading.changed}<span class="text-sm text-warn-text">Changed while you were reading</span>{/if}
	{#if memory.status === 'unconfirmed'}<Button needs="responder" {size} onclick={() => change('confirm')}>
			Confirm<span class="sr-only">{' '}{visible(memory.title)}</span>
		</Button>{/if}
	<Button needs="responder" {size} onclick={() => change('retire')}>
		Retire<span class="sr-only">{' '}{visible(memory.title)}</span>
	</Button>
</span>
