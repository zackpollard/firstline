<script lang="ts">
	import { api, call } from '#lib/api/index.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { memoryCall, memoryIds, shownMemories } from '#lib/room/memories.ts';
	import { Section, Notice } from '#lib/ui/index.ts';
	import Target from '#lib/parts/MemoryTarget.svelte';
	import { useRoom } from './room.svelte.ts';
	const room = useRoom();
	const calls = $derived(room.room.toolCalls.filter(memoryCall));
	const answers = resource(
		async (signal) =>
			Promise.all(
				calls.map(async (c) => {
					const output = c.outputCut
						? (await call(api.GET('/api/v1/toolcalls/{id}', { params: { path: { id: c.id } }, signal }))).output
						: c.output;
					return { tool: c.tool, ids: memoryIds(c.tool, output) };
				})
			),
		{ keep: true }
	);
	const shown = $derived(shownMemories(room.room.messages));
	const from = (tool: string) => answers.data?.filter((a) => a.tool === tool).flatMap((a) => a.ids) ?? [];
	const written = $derived(
		shared.memories.data?.filter((m) => m.incidentId === room.incident.id && m.author.kind === 'agent').map((m) => m.id) ?? []
	);
	const groups = $derived(
		[
			{ label: 'Shown to the responder', ids: shown },
			{ label: 'Recalled by the responder', ids: from('recall') },
			{ label: 'Written by the responder', ids: [...written, ...from('remember')] },
			{ label: 'Updated by the responder', ids: from('update_memory') }
		].filter((g) => g.ids.length)
	);
</script>

{#if groups.length || answers.error}
	<Section title="Memories">
		{#if answers.error}<Notice tone="warn">Some memories could not be loaded. {answers.error.message}</Notice>{/if}
		{#each groups as group}
			<p class="mt-2 text-sm text-ink-2">{group.label}</p>
			<ul>
				{#each [...new Set(group.ids)] as id (id)}<li><Target {id} /></li>{/each}
			</ul>
		{/each}
	</Section>
{/if}
