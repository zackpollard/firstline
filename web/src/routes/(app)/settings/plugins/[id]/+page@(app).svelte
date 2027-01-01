<script lang="ts">
	import FileText from '@lucide/svelte/icons/file-text';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import Undo2 from '@lucide/svelte/icons/undo-2';
	import Upload from '@lucide/svelte/icons/upload';
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, call, type PluginDetail } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { listed, visible } from '#lib/format.ts';
	import NeedsRole from '#lib/parts/NeedsRole.svelte';
	import Code from '#lib/plugins/Code.svelte';
	import Lines from '#lib/plugins/Lines.svelte';
	import Origin from '#lib/plugins/Origin.svelte';
	import { canAdd, canReplace, keyOf, kinds, spoken, stayed, titleOf } from '#lib/plugins/plugins.ts';
	import RemovePlugin from '#lib/plugins/RemovePlugin.svelte';
	import Review from '#lib/plugins/Review.svelte';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		CodeBlock,
		confirm,
		Dialog,
		Empty,
		focusIfLost,
		Loadable,
		Managed,
		Menu,
		Notice,
		PageHeader,
		Problem,
		Section,
		Sheet,
		Switch,
		Time,
		toast,
		Who
	} from '#lib/ui/index.ts';

	const id = $derived(page.params['id']!);
	const admin = session.can('admin');
	const plugin = resource(
		(signal) =>
			admin ? call(api.GET('/api/v1/plugins/{id}', { params: { path: { id } }, signal })) : new Promise<never>(() => {}),
		{ on: ['settings.changed', 'check.changed'] }
	);
	const back = { href: resolve('settings/plugins'), label: 'Plugins' };

	const source = async () => (await call(api.GET('/api/v1/plugins/{id}/source', { params: { path: { id } } }))).file;
	let text = $state('');
	let reading = $state(false);
	let removing = $state(false);
	/** Goes up after each time that something was added here, because the form starts over then. */
	let added = $state(0);

	/** What came from it, also from an earlier version of its file. */
	const came = $derived.by(() => {
		if (!plugin.data) return [];
		const now = plugin.data.items
			.filter((item) => item.itemId)
			.map((item) => ({ ...item, key: keyOf(item), title: titleOf(item), gone: false }));
		const before = plugin.data.left.map((left) => ({
			...left,
			key: keyOf(left),
			title: titleOf(left),
			gone: !plugin.data!.problem, // without its file, nobody can tell
			running: undefined,
			draft: false
		}));
		return [...now, ...before];
	});
	async function use(it: PluginDetail, enabled: boolean) {
		await call(api.POST('/api/v1/plugins/{id}/enabled', { params: { path: { id } }, body: { enabled } }));
		toast.ok(enabled ? `${visible(it.name)} counts again.` : `${visible(it.name)} is off. What came from it doesn't count.`);
		await plugin.refresh();
	}
	function goBack(it: PluginDetail) {
		const brought = it.items.filter((item) => item.itemId && item.added && !item.changed).map(spoken);
		return confirm({
			title: `Go back to ${visible(it.name)} ${it.before}?`,
			effects: [
				'What the update replaced goes back to how it was.',
				...(brought.length ? [`This deletes what the update added: ${visible(listed(brought, 20))}.`] : []),
				...it.items
					.filter((item) => item.kind === 'monitor' && item.replaced && item.running && !item.changed)
					.map((item) => visible(`The monitor ${item.title} stays on and follows the earlier rules at once.`)),
				...it.items
					.filter((item) => item.replaced && item.back?.length && !item.changed)
					.map((item) =>
						visible(`After that, the monitor ${listed(item.back!, 20)} sends ${item.name} as it was before, without asking.`)
					),
				'What somebody changed, added or set up since then stays as it is.',
				...(it.items.some((item) => item.itemId && ['request', 'toolServer'].includes(item.kind))
					? ['Whether a request asks, and what a tool server’s tools may do, go back too.']
					: []),
				`To have ${it.version} again, you need its file.`
			],
			action: `Go back to ${it.before}`,
			danger: true,
			run: async () => {
				const changed = await call(
					api.POST('/api/v1/plugins/{id}/back', {
						params: { path: { id } },
						body: { installed: it.sha256, before: it.beforeSha256 }
					})
				);
				toast.ok(visible(`${it.name} is ${it.before} again.${stayed(changed)}`));
				await plugin.refresh();
			}
		});
	}
</script>

{#if !admin}
	<PageHeader title="Plugin" {back} />
	<NeedsRole role="admin" what="This page" />
{:else if plugin.error?.status === 404 && !removing}
	<PageHeader title="Plugin" {back} />
	<Problem error={plugin.error} />
{:else}
	<Loadable from={plugin} rows={8}>
		{#snippet children(it)}
			<PageHeader title="{visible(it.name)} {it.version}" {back}>
				{#snippet actions()}
					{#if !it.managed}
						<Switch label={it.enabled ? 'On' : 'Off'} checked={it.enabled} onchange={(on) => use(it, on)} class="gap-3! pr-2" />
						<Button icon={Upload} href={resolve('settings/plugins/add')}>Update</Button>
					{/if}
					<Menu
						label="More for {visible(it.name)}"
						items={[
							{
								label: 'Show the file',
								icon: FileText,
								blocked: !it.lines.length && 'It can’t be read',
								run: async () => {
									text = await source();
									reading = true;
								}
							},
							...(it.before ? [{ label: `Go back to ${it.before}`, icon: Undo2, run: () => goBack(it) }] : []),
							...(it.managed ? [] : [{ label: 'Remove', icon: Trash2, danger: true, run: () => void (removing = true) }])
						]}
					/>
				{/snippet}
				<div class="max-w-2xl space-y-3 empty:hidden">
					{#if it.managed}
						<Managed look="notice">
							Your config files pin this file. Update or remove it there. What you add from it here is yours, and they leave it
							alone.
						</Managed>
					{/if}
					{#if it.problem}
						<Notice tone="bad" title="Its file can't be used">
							{visible(it.problem)}
							{#snippet actions()}
								{#if !it.managed}<Button href={resolve('settings/plugins/add')}>Choose its file</Button>{/if}
							{/snippet}
						</Notice>
					{/if}
					{#if !it.enabled}
						<Notice tone="idle" title="It's switched off">
							Its requests can't run, its runbooks and check rules don't count, its tool servers aren't asked{#if it.provides.length},
								and its code doesn't run{/if}. An app report that uses one of its requests turns unknown. It stays on or off as
							you left it. Nothing is deleted.
						</Notice>
					{/if}
				</div>
			</PageHeader>

			<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_21rem]">
				<div class="min-w-0 space-y-10">
					{#if it.provides.length || it.uses.length}<Code plugin={it} />{/if}
					{#if it.items.length || came.length || !it.provides.length}
						<Section title="What came from it" count={came.length}>
							{#if came.length}
								<ul class="divide-y divide-line border-y border-line">
									{#each came as item (item.key)}
										<li class="py-3">
											<a class="link font-semibold wrap-anywhere" href={kinds[item.kind].href(item)}>{visible(item.title)}</a>
											<p class="text-sm text-ink-2">
												{kinds[item.kind].one}{#if item.draft}. A draft, so the responder can't see it until somebody takes it
													over{/if}{#if item.kind === 'monitor' && !item.gone}{item.running
														? '. Turned on'
														: '. Turned off. Open it to try it under Edit and turn it on'}{/if}{#if item.changed}. Changed here{/if}{#if item.gone}.
													No longer in the plugin{/if}
											</p>
										</li>
									{/each}
								</ul>
							{:else}
								<Empty title="Nothing yet">{it.problem ? 'Nothing came from it.' : 'Pick below what you want from it.'}</Empty>
							{/if}
						</Section>
					{/if}
					{#if it.items.some((item) => !item.itemId || canReplace(item))}
						{#key `${it.sha256} ${added}`}
							<Review
								look={it}
								file={source}
								ondone={async (saved) => {
									plugin.set(saved);
									added += 1;
									toast.ok('Saved.');
									await tick();
									focusIfLost(() => document.querySelector('h1'));
								}}
							/>
						{/key}
					{/if}
				</div>
				<div class="min-w-0 space-y-10">
					{#snippet agreed()}
						{#if it.agreedAt}<Who actor={it.agreedBy} />, <Time at={it.agreedAt} />{/if}
					{/snippet}
					<Section title="Where it's from">
						<Origin of={it} more={[!!it.agreedAt && { label: 'Installed', value: agreed }]} />
					</Section>
					{#if it.lines.length}
						<Section title="What was agreed to"><Lines lines={it.lines} narrow /></Section>
					{/if}
				</div>
			</div>

			<Sheet bind:open={reading} title="The file of {visible(it.name)}">
				<CodeBlock code={text} label="File" wrap />
			</Sheet>
			<Dialog bind:open={removing} title="Remove {visible(it.name)}?">
				<RemovePlugin
					plugin={it}
					onclose={() => (removing = false)}
					onremoved={async (changed) => {
						removing = false;
						toast.ok(visible(`${it.name} is removed.${stayed(changed)}`));
						await goto(back.href);
					}}
				/>
			</Dialog>
		{/snippet}
	</Loadable>
{/if}
