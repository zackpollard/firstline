<script lang="ts">
	import Pencil from '@lucide/svelte/icons/pencil';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, ApiError, call, type Runbook } from '#lib/api/index.ts';
	import { loadChecks, loadRunbooks } from '#lib/config/load.ts';
	import Reach from '#lib/config/Reach.svelte';
	import { runbookReach, withoutTitle } from '#lib/config/runbooks.ts';
	import { shared } from '#lib/data/index.ts';
	import { listed } from '#lib/format.ts';
	import FromPlugin from '#lib/parts/FromPlugin.svelte';
	import {
		Button,
		CodeBlock,
		confirm,
		Facts,
		Loadable,
		Managed,
		Markdown,
		Menu,
		Notice,
		PageHeader,
		Problem,
		Section,
		Time,
		toast,
		focusIfLost
	} from '#lib/ui/index.ts';
	import RunbookEditor from '../RunbookEditor.svelte';

	const id = $derived(page.params['id']!);
	const runbooks = loadRunbooks();
	const checks = loadChecks();

	let editing = $state(false);
	const components = $derived(shared.components.data ?? []);

	/** Says that somebody has read a plugin's draft, as it is now, and stands behind it. */
	async function takeOver({ title, slug, body, components, checks, updatedAt }: Runbook) {
		const saved = await call(
			api.PUT('/api/v1/runbooks/{id}', {
				params: { path: { id } },
				body: { title, slug, body, components, checks, updatedAt, draft: false }
			})
		);
		runbooks.set((runbooks.data ?? []).map((r) => (r.id === saved.id ? saved : r)));
		toast.ok(`${saved.title} is yours. The responder uses it from now on.`);
		await tick();
		focusIfLost(() => document.querySelector('h1'));
	}

	async function remove(runbook: Runbook) {
		const about = runbookReach(runbook, components, []).components.map((c) => c.name);
		const gone = await confirm({
			title: `Delete the runbook ${runbook.title}?`,
			body: `${about.length ? `The responder no longer gets it for incidents about ${listed(about)}. ` : ''}This can't be undone.`,
			action: 'Delete runbook',
			danger: true,
			run: () => call(api.DELETE('/api/v1/runbooks/{id}', { params: { path: { id: runbook.id } } }))
		});
		if (!gone) return;
		toast.ok(`${runbook.title} deleted.`);
		await goto(resolve('runbooks'));
	}
</script>

<Loadable from={runbooks} rows={8}>
	{#snippet children(list)}
		{const runbook = $derived(list.find((r) => r.id === id))}
		{#if !runbook}
			<PageHeader title="Runbook" back={{ href: resolve('runbooks'), label: 'Runbooks' }} />
			<Problem error={new ApiError(404, '')} />
		{:else if editing}
			<PageHeader title="Edit {runbook.title}" back={{ href: resolve('runbooks'), label: 'Runbooks' }} />
			{#key runbook.id}
				<RunbookEditor
					{runbook}
					checks={checks.data ?? []}
					ondone={async (saved) => {
						runbooks.set(list.map((r) => (r.id === saved.id ? saved : r)));
						editing = false;
					}}
					oncancel={() => (editing = false)}
				/>
			{/key}
		{:else}
			{#snippet actions()}
				{#if !runbook.managed}
					<Button icon={Pencil} needs="responder" onclick={() => void (editing = true)}>Edit</Button>
					<Menu
						label="More for {runbook.title}"
						items={[{ label: 'Delete', icon: Trash2, danger: true, needs: 'responder', run: () => void remove(runbook) }]}
					/>
				{/if}
			{/snippet}
			{#snippet changed()}<Time at={runbook.updatedAt} />{/snippet}
			{#snippet slug()}<span class="font-mono text-sm">{runbook.slug}</span>{/snippet}

			<PageHeader title={runbook.title} back={{ href: resolve('runbooks'), label: 'Runbooks' }} {actions}>
				<FromPlugin from={runbook} />
				{#if runbook.managed}<div class="max-w-xl"><Managed look="notice" /></div>{/if}
				{#if runbook.draft}
					<Notice tone="idle" title="A draft that nobody has taken over" class="mt-3 max-w-2xl">
						A plugin brought it. The responder can't see it, because a runbook tells it what to do. Read it to the end, then take
						it over or delete it. You can change it first.
						{#snippet actions()}
							<Button look="primary" needs="responder" onclick={() => takeOver(runbook)}>Take it over</Button>
						{/snippet}
					</Notice>
				{/if}
			</PageHeader>
			<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_21rem]">
				<div class="min-w-0 border-t-2 border-ink pt-5 text-[1.0625rem]">
					{#if runbook.draft && runbook.body.trim()}
						<!-- Markdown can hold what a page doesn't show, such as a comment, and the responder reads all of it. -->
						<p class="mb-3 text-base text-ink-2">Shown as it's written, because the responder reads every word of it.</p>
						<CodeBlock code={runbook.body} label="The runbook" wrap />
					{:else if runbook.body.trim()}<Markdown text={withoutTitle(runbook.body, runbook.title)} />{:else}<p class="text-ink-2">
							Nothing written yet.
						</p>{/if}
				</div>
				<div class="min-w-0 space-y-10">
					<Section title="Goes with">
						<Reach {runbook} {components} checks={checks.data ?? []} />
					</Section>
					<Section title="Details">
						<Facts
							facts={[
								{ label: 'Changed', value: changed },
								{ label: 'Short name', value: slug }
							]}
						/>
					</Section>
				</div>
			</div>
		{/if}
	{/snippet}
</Loadable>
