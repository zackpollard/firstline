<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import { resolve } from '$app/paths';
	import { api, call } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { dotted, plural, visible } from '#lib/format.ts';
	import Lock from '#lib/plugins/Lock.svelte';
	import { ownPlugins } from '#lib/plugins/plugins.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Empty, Glyph, Loadable, Managed, PageTitle, Section, Time } from '#lib/ui/index.ts';

	const plugins = resource((signal) => call(api.GET('/api/v1/plugins', { signal })), {
		on: ['settings.changed'],
		maxAge: 30_000 // no event says that one's code failed
	});
</script>

{#snippet add(primary: boolean)}
	<Button look={primary ? 'primary' : 'plain'} icon={Plus} href={resolve('settings/plugins/add')}>Add a plugin</Button>
{/snippet}

<PageTitle title="Plugins · Settings" />
<Section
	title="Plugins"
	help="A plugin is one file that somebody shares, with requests, app reports, runbooks, check rules and tool servers for an app, or with code that adds a secret store. You see what's in it first, and pick what you want."
>
	{#snippet actions()}{#if plugins.data?.length}{@render add(false)}{/if}{/snippet}
	{#if session.can('admin')}<div class="mb-6 max-w-2xl empty:hidden"><Lock /></div>{/if}
	<Loadable from={plugins} rows={3}>
		{#snippet children(list)}
			{#if list.length}
				<ul class="divide-y divide-line border-y border-line">
					{#each list as plugin (plugin.id)}
						<li class="py-4">
							<p class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
								<a href={resolve(`settings/plugins/${plugin.id}`)} class="link text-lg font-semibold">{visible(plugin.name)}</a>
								<span class="figures text-ink-2">{plugin.version}</span>
								{#if !plugin.enabled}<span class="rounded-sm bg-sunken px-1.5 py-0.5 text-sm text-ink-2">Off</span>{/if}
								{#if plugin.managed}<Managed />{/if}
							</p>
							<p class="text-sm text-ink-2">
								{dotted([
									plugin.by && `Plugin by ${visible(plugin.by)}`,
									plugin.items ? `${plural(plugin.items, 'thing')} came from it` : plugin.uses ? '' : 'Nothing came from it yet',
									plugin.uses ? `${plural(plugin.uses, 'thing')} ${plugin.uses > 1 ? 'use' : 'uses'} its code` : ''
								])}
								{#if plugin.crashedAt}<br />Its code last stopped with a mistake <Time at={plugin.crashedAt} />{/if}
							</p>
							{#if plugin.problem}
								<p class="mt-1.5 flex max-w-prose gap-1.5 text-sm font-medium text-bad-text">
									<Glyph shape="cross" class="mt-[0.2em] text-bad" />{visible(plugin.problem)}
								</p>
							{/if}
						</li>
					{/each}
				</ul>
			{:else}
				<Empty title="No plugins yet">
					Somebody may have written down already how to look after an app you run: what the responder can ask it, what it can do
					there, and what helps when it fails. Nothing happens without you. Each request waits for your approval, and the
					responder can't see a runbook before you've read it. Firstline has
					<a class="link" href={ownPlugins} target="_blank" rel="noopener noreferrer">some of its own</a>, such as the ones for
					Immich, Home Assistant and Scrutiny.
					{#snippet actions()}{@render add(true)}{/snippet}
				</Empty>
			{/if}
		{/snippet}
	</Loadable>
</Section>
