<!-- What a tool server offers right now, asked from the server itself. -->
<script lang="ts">
	import { api, call, type McpServer } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { plural, visible } from '#lib/format.ts';
	import { Button, Empty, Notice, Skeleton, Status } from '#lib/ui/index.ts';

	let { server }: { server: McpServer } = $props();
	const tools = resource((signal) =>
		call(api.GET('/api/v1/mcp-servers/{id}/tools', { params: { path: { id: server.id } }, signal }))
	);
</script>

{#if tools.error}
	<Notice tone="bad" title="{server.name} didn't answer">
		{visible(tools.error.message)} Until it does, the responder works without its tools.
		{#snippet actions()}<Button size="small" onclick={() => tools.refresh()}>Try again</Button>{/snippet}
	</Notice>
{:else if tools.data?.length}
	<p class="text-ink-2">It answered with {plural(tools.data.length, 'tool')}.</p>
	<ul class="mt-3 divide-y divide-line border-y border-line">
		{#each tools.data as tool (tool.name)}
			<li class="py-3">
				<p class="flex flex-wrap items-baseline justify-between gap-x-4">
					<span class="font-mono text-sm font-semibold break-all">{visible(tool.name)}</span><Status
						group="toolClass"
						value={tool.class}
					/>
				</p>
				<p class="mt-0.5 text-sm text-ink-2">{visible(tool.description)}</p>
			</li>
		{/each}
	</ul>
{:else if tools.data}
	<Empty title="No tools">It answered, but doesn't offer any.</Empty>
{:else}
	<p class="mb-3 text-ink-2" role="status">Asking {server.name}…</p>
	<Skeleton rows={3} />
{/if}
