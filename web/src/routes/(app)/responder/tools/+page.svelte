<script lang="ts">
	import Named from '#lib/requests/Named.svelte';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { api, call, type McpServer } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import FromPlugin from '#lib/parts/FromPlugin.svelte';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		confirm,
		Dialog,
		Empty,
		Glyph,
		Loadable,
		Managed,
		Menu,
		PageTitle,
		Section,
		Sheet,
		Status,
		Switch,
		toast
	} from '#lib/ui/index.ts';
	import GitHub from './GitHub.svelte';
	import Repositories from './Repositories.svelte';
	import type { AppAdvice } from './RepositoryForm.svelte';
	import ServerForm from './ServerForm.svelte';
	import ServerTools from './ServerTools.svelte';

	const servers = resource((signal) => call(api.GET('/api/v1/mcp-servers', { signal })), { on: ['settings.changed'] });
	const admin = session.can('admin');

	let advice = $state.raw<AppAdvice>();
	let dialog = $state(false);
	let sheet = $state(false);
	let chosen = $state.raw<McpServer>();
	function edit(server: McpServer | undefined) {
		chosen = server;
		dialog = true;
	}
	function look(server: McpServer) {
		chosen = server;
		sheet = true;
	}

	async function use(server: McpServer, enabled: boolean) {
		const { name, slug, url, readTools } = server;
		const body = { name, slug, url, readTools, class: server.class as 'write', enabled };
		await call(api.PUT('/api/v1/mcp-servers/{id}', { params: { path: { id: server.id } }, body }));
		toast.ok(enabled ? `The responder can use ${name} again.` : `${name} is off. The responder can't use its tools.`);
		await servers.refresh();
	}
	const remove = (server: McpServer) =>
		confirm({
			title: `Disconnect ${server.name}?`,
			effects: [
				'The responder loses its tools at once, also in incidents it is working on.',
				`Rules about ${server.slug}__ tools stay, and do nothing. Its stored headers are deleted.`
			],
			action: 'Disconnect server',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/mcp-servers/{id}', { params: { path: { id: server.id } } }));
				toast.ok(`${server.name} disconnected.`);
				await servers.refresh();
			}
		});
</script>

{#snippet add()}<Button look="primary" icon={Plus} onclick={() => edit(undefined)}>Connect a server</Button>{/snippet}

<PageTitle title="Connected tools · Responder" />
<Section
	title="Tool servers"
	help="Anything that speaks MCP can give the responder more tools, such as your storage or your metrics. They follow the same rules as everything else."
>
	{#snippet actions()}{#if admin && servers.data?.length}{@render add()}{/if}{/snippet}
	<Loadable from={servers} rows={3}>
		{#snippet children(list)}
			{#if list.length}
				<ul class="divide-y divide-line border-y border-line">
					{#each list as server (server.id)}
						<li class="flex flex-wrap items-center gap-x-6 gap-y-3 py-4">
							<div class={['min-w-0 flex-1 basis-72', !server.enabled && 'text-ink-3']}>
								<p class="flex flex-wrap items-center gap-x-3 gap-y-1">
									<span class="text-lg font-semibold">{server.name}</span>
									{#if !server.enabled}<span class="rounded-sm bg-sunken px-1.5 py-0.5 text-sm text-ink-2">Off</span>{/if}
									{#if server.managed}<Managed />{/if}
									<FromPlugin from={server} />
								</p>
								<p class="font-mono text-sm break-all text-ink-2">{server.url}</p>
								<p class="mt-1 flex flex-wrap items-baseline gap-x-2 text-sm text-ink-2">
									<span>Its tools count as</span><Status group="toolClass" value={server.class} />
									{#if server.readTools.length}
										<span>
											except <span class="font-mono">{server.readTools.join(', ')}</span>, which only {server.readTools.length > 1
												? 'look'
												: 'looks'}
										</span>
									{/if}
								</p>
								{#if server.lastError}
									<p class="mt-1.5 flex gap-1.5 text-sm font-medium text-bad-text">
										<Glyph shape="cross" class="mt-[0.2em] text-bad" />Didn't answer the last time: {visible(server.lastError)}
									</p>
								{/if}
							</div>
							{#if admin}
								<div class="flex items-center gap-3">
									<Button size="small" blocked={!server.enabled && 'It is off'} onclick={() => look(server)}>
										Look at its tools
									</Button>
									{#if !server.managed}
										<Switch bare label="Use {server.name}" checked={server.enabled} onchange={(on) => use(server, on)} />
										<Menu
											label="More for {server.name}"
											items={[
												{ label: 'Edit', icon: Pencil, run: () => edit(server) },
												{ label: 'Disconnect', icon: Trash2, danger: true, run: () => remove(server) }
											]}
										/>
									{/if}
								</div>
							{/if}
						</li>
					{/each}
				</ul>
			{:else}
				<Empty title="No tool servers">
					The responder works with the tools of your hosts. Connect a server when something you run has its own MCP endpoint.
					{#snippet actions()}{#if admin}{@render add()}{/if}{/snippet}
				</Empty>
			{/if}
		{/snippet}
	</Loadable>
</Section>

{#if session.can('admin')}<Named /><GitHub bind:advice /><Repositories {advice} />{/if}

<Dialog bind:open={dialog} title={chosen ? `Edit ${chosen.name}` : 'Connect a tool server'}>
	<ServerForm server={chosen} onsaved={() => servers.refresh()} onclose={() => (dialog = false)} />
</Dialog>
{#if chosen}
	<Sheet bind:open={sheet} title="Tools of {chosen.name}" onclose={() => void servers.refresh()}>
		<ServerTools server={chosen} />
	</Sheet>
{/if}
