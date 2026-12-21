<script lang="ts">
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { api, call, explain, versionOf, type Repository } from '#lib/api/index.ts';
	import { Resource, resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { Button, confirm, Dialog, Empty, Glyph, Loadable, Managed, Menu, Section, toast } from '#lib/ui/index.ts';
	import RepositoryForm, { type AppAdvice } from './RepositoryForm.svelte';
	let { advice }: { advice?: AppAdvice } = $props();

	const repositories = resource((signal) => call(api.GET('/api/v1/repositories', { signal })), { on: ['settings.changed'] });
	type Loaded = Resource<Repository & { version: string }>;
	let editor = $state.raw<{ name: string | undefined; repository: Loaded | undefined; close: () => void }>();
	function edit(row?: Repository) {
		// The list may be older than what someone else has saved, and it has no version to save with.
		const repository =
			row &&
			new Resource(async (signal) => {
				const { data, response } = await api.GET('/api/v1/repositories/{id}', { params: { path: { id: row.id } }, signal });
				return { ...data!, version: versionOf(response) };
			});
		void repository?.refresh();
		const current = {
			name: row?.name,
			repository,
			close: () => {
				if (editor === current) editor = undefined;
			}
		};
		editor = current;
	}
	let results = $state<Record<string, { pending: boolean; failed?: boolean; text: string }>>({});
	async function test(repo: Repository, created = false) {
		const { id } = repo;
		results[id] = { pending: true, text: 'Testing the connection…' };
		const pending = results[id];
		try {
			await call(api.POST('/api/v1/repositories/{id}/test', { params: { path: { id } } }));
			if (results[id] !== pending) return;
			results[id] = { pending: false, text: 'Connection worked. The responder can read this branch.' };
		} catch (error) {
			const reason = visible(explain(error));
			if (results[id] !== pending) return;
			results[id] = {
				pending: false,
				failed: true,
				text: (created ? 'Repository saved. ' : '') + 'Connection test failed. ' + reason
			};
		}
	}
	function saved(repo: Repository, created: boolean) {
		const rows = repositories.data ?? [];
		repositories.set(rows.some((r) => r.id === repo.id) ? rows.map((r) => (r.id === repo.id ? repo : r)) : [repo, ...rows]);
		delete results[repo.id];
		if (created) void test(repo, true);
		else toast.ok(`${repo.name} saved.`);
	}
	function remove(repo: Repository) {
		return confirm({
			title: `Disconnect ${visible(repo.name)}?`,
			body:
				'The responder will lose access to the files and history in this repository, including during open incidents.' +
				(repo.public ? '' : ' Firstline will delete the saved credential.'),
			action: 'Disconnect repository',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/repositories/{id}', { params: { path: { id: repo.id } } }));
				delete results[repo.id];
				toast.ok(`${repo.name} disconnected.`);
				await repositories.refresh();
			}
		});
	}
</script>

{#snippet add()}<Button look="primary" icon={Plus} onclick={() => edit()}>Connect a repository</Button>{/snippet}
<Section
	class="mt-10"
	title="Repositories"
	help="The responder can read files and Git history. You can also let it propose changes for an admin to approve."
>
	{#snippet actions()}{#if repositories.data?.length}{@render add()}{/if}{/snippet}
	<Loadable from={repositories} rows={2}>
		{#snippet children(list)}
			{#if list.length}
				<ul class="divide-y divide-line border-y border-line">
					{#each list as repo (repo.id)}
						{const result = $derived(results[repo.id])}
						<li class="flex flex-wrap items-center gap-x-6 gap-y-3 py-4 wrap-anywhere">
							<div class="min-w-0 flex-1 basis-72">
								<p class="flex flex-wrap items-center gap-x-3 gap-y-1">
									<span class="text-lg font-semibold">{visible(repo.name)}</span>{#if repo.managed}<Managed />{/if}
								</p>
								<p class="font-mono text-sm text-ink-2">{visible(repo.url)}</p>
								<p class="mt-1 text-sm text-ink-2">Branch <span class="font-mono">{visible(repo.branch)}</span></p>
								{#if repo.changes}<p class="text-sm text-ink-2">
										Can propose changes on <code>{visible(repo.changes.branch)}</code>
									</p>{/if}
								<p
									role="status"
									class={[
										'flex gap-1.5 text-sm font-medium not-empty:mt-1.5',
										result?.failed ? 'text-bad-text' : result?.pending ? 'text-ink-2' : 'text-ok-text'
									]}
								>
									{#if result}
										{#if !result.pending}
											<Glyph shape={result.failed ? 'cross' : 'ok'} class="mt-[0.2em] {result.failed ? 'text-bad' : 'text-ok'}" />
										{/if}
										<span><span class="sr-only">{repo.name}. </span>{result.text}</span>
									{/if}
								</p>
							</div>
							<div class="flex items-center gap-3">
								<Button size="small" aria-label="Test {repo.name}" busy={result?.pending ?? false} onclick={() => test(repo)}>
									{result?.pending ? 'Testing…' : 'Test'}
								</Button>
								{#if !repo.managed}
									<Menu
										label="More for {repo.name}"
										items={[
											{ label: 'Edit', icon: Pencil, run: () => edit(repo) },
											{ label: 'Disconnect', icon: Trash2, danger: true, run: () => remove(repo) }
										]}
									/>
								{/if}
							</div>
						</li>
					{/each}
				</ul>
			{:else}
				<Empty title="No repositories connected" actions={add} />
			{/if}
		{/snippet}
	</Loadable>
</Section>
{#if editor}
	{const { name, repository, close } = $derived(editor)}
	<Dialog open title={name ? `Edit ${name}` : 'Connect a repository'} onclose={close}>
		{#if repository}
			<Loadable from={repository}>
				{#snippet children()}<RepositoryForm {advice} {repository} onsaved={saved} onclose={close} />{/snippet}
			</Loadable>
		{:else}
			<RepositoryForm {advice} onsaved={saved} onclose={close} />
		{/if}
	</Dialog>
{/if}
