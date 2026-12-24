<script lang="ts">
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { api, call, type PublishTarget, type PublishTargetStatus } from '#lib/api/index.ts';
	import { byline, missing, nameOf, providerOf } from '#lib/config/catalog.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { listed, visible } from '#lib/format.ts';
	import { destination, targetBody } from '#lib/people/publishing.ts';
	import { cantSave, saveSettings } from '#lib/people/settings.ts';
	import SettingsLocked from '#lib/people/SettingsLocked.svelte';
	import {
		Button,
		confirm,
		Dialog,
		Empty,
		Glyph,
		Loadable,
		Menu,
		PageTitle,
		Section,
		Switch,
		Time,
		toast
	} from '#lib/ui/index.ts';
	import TargetForm from './TargetForm.svelte';

	const status = resource((signal) => call(api.GET('/api/v1/publish', { signal })), {
		on: ['settings.changed', 'incident.*', 'update.posted', 'component.status', 'maintenance.changed'],
		every: 5_000
	});
	const secrets = resource((signal) => call(api.GET('/api/v1/secrets', { signal })), { on: ['settings.changed'] });
	const targets = $derived(shared.settings.data?.publish.targets ?? []);
	const stateOf = (target: PublishTarget): PublishTargetStatus | undefined => status.data?.find((s) => s.targetId === target.id);

	let dialog = $state(false);
	let editing = $state.raw<PublishTarget>();
	function edit(target: PublishTarget | undefined) {
		editing = target;
		dialog = true;
	}

	/** Asks for a copy now, then waits for every place to have been tried. The server doesn't announce it. */
	async function publish() {
		const before = new Map(targets.map((t) => [t.id, stateOf(t)?.lastAttempt]));
		await call(api.POST('/api/v1/publish'));
		const wanted = targets.filter((t) => t.enabled);
		const tried = () => wanted.every((t) => stateOf(t)?.lastAttempt !== before.get(t.id));
		for (let i = 0; i < 12 && !tried(); i++) {
			if (i) await new Promise((resolve) => setTimeout(resolve, 2_000));
			await status.refresh();
		}
		const failed = wanted.filter((t) => stateOf(t)?.lastError);
		if (!tried()) toast.ok("It's still publishing. This page shows when it's done.");
		else if (failed.length) toast.error(`Publishing to ${listed(failed.map((t) => t.id))} failed. The reason is in the list.`);
		else toast.ok('The copies are up to date.');
	}

	/** Changes the list as it is on the server by then, so quick clicks and other people's edits don't undo each other. */
	const change = (edit: (list: PublishTarget[]) => PublishTarget[]) =>
		saveSettings('publish', ({ targets }) => ({ targets: edit(targets).map(targetBody) }));
	const locked = $derived(cantSave('publish'));

	async function use(target: PublishTarget, enabled: boolean) {
		await change((list) => list.map((t) => (t.id === target.id ? { ...t, enabled } : t)));
		toast.ok(enabled ? `Publishing to ${target.id} again.` : `${target.id} gets no more copies. The last one stays there.`);
		await status.refresh();
	}
	const remove = (target: PublishTarget) =>
		confirm({
			title: `Stop publishing to ${target.id} and forget it?`,
			effects: [
				'The last copy stays where it is, and gets out of date. Delete it there if nobody should see it.',
				...(target.secretName ? [`The secret ${target.secretName} stays stored.`] : [])
			],
			action: 'Remove it',
			danger: true,
			run: async () => {
				await change((list) => list.filter((t) => t.id !== target.id));
				toast.ok(`${target.id} removed.`);
				await status.refresh();
			}
		});
</script>

{#snippet add(primary: boolean)}
	{#if !locked}
		<Button look={primary ? 'primary' : 'plain'} icon={Plus} onclick={() => edit(undefined)}>Add a place</Button>
	{/if}
{/snippet}

<PageTitle title="Publishing · Settings" />
<Section
	title="Publishing"
	help="Firstline can put a copy of the status page somewhere else after every change. Point your status address at the copy, and the page stays up when this server is down."
>
	{#snippet actions()}
		{#if targets.length}
			{@render add(false)}
			<Button look="primary" blocked={!targets.some((t) => t.enabled) && 'Every place is off'} onclick={publish}>
				Publish now
			</Button>
		{/if}
	{/snippet}
	<SettingsLocked section="publish" class="mb-5" />
	<Loadable from={shared.settings}>
		{#snippet children()}
			{#if targets.length}
				<ul class="divide-y divide-line border-y border-line">
					{#each targets as target (target.id)}
						{const state = $derived(stateOf(target))}
						{const gone = $derived(missing('targets', target.kind))}
						<li class="flex flex-wrap items-center gap-x-6 gap-y-3 py-4">
							<div class={['min-w-0 flex-1 basis-72', !target.enabled && 'text-ink-3']}>
								<p class="flex flex-wrap items-baseline gap-x-2.5">
									<span class="text-lg font-semibold">{target.id}</span><span class="text-ink-2">
										{[nameOf('targets', target.kind), byline(providerOf('targets', target.kind))].filter(Boolean).join(' · ')}
									</span>
								</p>
								<p class="font-mono text-sm break-all text-ink-2">{destination(target)}</p>
								<p class="mt-1.5 text-sm">
									{#if gone}
										<span class="flex gap-1.5 font-medium text-bad-text">
											<Glyph shape="cross" class="mt-[0.2em] text-bad" /><span>{gone}</span>
										</span>
										<span class="mt-0.5 block text-ink-2">
											It gets no copies until Firstline has it. Its settings stay as they are.
										</span>
									{:else if !target.enabled}<span class="text-ink-2">Off</span>
									{:else if state?.lastError}
										<span class="flex gap-1.5 font-medium text-bad-text">
											<Glyph shape="cross" class="mt-[0.2em] text-bad" /><span>Failed: {visible(state.lastError)}</span>
										</span>
										<span class="mt-0.5 block text-ink-2">
											{#if state.lastSuccess}The copy there is from <Time at={state.lastSuccess} />.{:else}No copy has arrived
												there yet.{/if}
											It tries again every minute.
										</span>
									{:else if state?.lastSuccess}
										<span class="inline-flex items-center gap-1.5 text-ink-2">
											<Glyph shape="ok" class="text-ok" /><span>Published <Time at={state.lastSuccess} /></span>
										</span>
									{:else}<span class="text-ink-2">Waiting for the first copy</span>{/if}
								</p>
							</div>
							{#if !locked}<div class="flex items-center gap-3">
									<Switch bare label="Publish to {target.id}" checked={target.enabled} onchange={(on) => use(target, on)} />
									<Menu
										label="More for {target.id}"
										items={[
											{ label: 'Edit', icon: Pencil, blocked: gone, run: () => edit(target) },
											{ label: 'Remove', icon: Trash2, danger: true, run: () => remove(target) }
										]}
									/>
								</div>{/if}
						</li>
					{/each}
				</ul>
			{:else}
				<Empty title="Only here, for now">
					The status page is served by Firstline itself, so when this server is down, the page is too. Add a storage bucket,
					GitHub Pages or a folder to keep a copy.
					{#snippet actions()}{@render add(true)}{/snippet}
				</Empty>
			{/if}
		{/snippet}
	</Loadable>
</Section>

<Dialog bind:open={dialog} title={editing ? `Edit ${editing.id}` : 'Add a place to publish to'}>
	<TargetForm
		target={editing}
		all={targets}
		{change}
		secrets={secrets.data ?? []}
		onsaved={() => Promise.all([status.refresh(), secrets.refresh()])}
		onclose={() => (dialog = false)}
	/>
</Dialog>
