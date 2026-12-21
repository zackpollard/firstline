<script module lang="ts">
	/** What to say about choosing the GitHub App. */
	export interface AppAdvice {
		read: string;
		change: string;
	}
</script>

<script lang="ts">
	import { tick, untrack } from 'svelte';
	import { api, ApiError, call, ifMatch, type Repository, type RepositoryInput } from '#lib/api/index.ts';
	import type { Resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import {
		Button,
		Choice,
		Field,
		focusIfLost,
		Form,
		form,
		Input,
		invalid,
		Notice,
		PasswordInput,
		Switch,
		Textarea
	} from '#lib/ui/index.ts';

	type Loaded = Repository & { version: string };
	interface Props {
		/** Missing when no GitHub App is connected. */
		advice?: AppAdvice;
		/** The one to edit, already loaded. Without it the form connects another one. */
		repository?: Resource<Loaded>;
		onsaved: (repo: Repository, created: boolean) => void;
		onclose: () => void;
	}
	let { advice, repository, onsaved, onclose }: Props = $props();
	const connected = $derived(!!advice);
	/** What the form is based on. That's what the person has seen, and not always the newest. */
	let original = $state.raw(untrack(() => repository?.data));
	const newer = $derived(repository?.data?.version !== original?.version);
	let replacing = $state(false);
	let controls = $state<HTMLDivElement>();
	async function replaceCredential() {
		replacing = true;
		await tick();
		(controls?.querySelector<HTMLElement>('input:checked') ?? controls?.querySelector<HTMLElement>('input, textarea'))?.focus();
	}
	const empty = () => ({ token: '', username: '', privateKey: '', knownHosts: '' });
	const valuesOf = (repo?: Repository) => ({
		name: repo?.name ?? '',
		url: repo?.url ?? '',
		branch: repo?.branch ?? 'main',
		description: repo?.description ?? '',
		hidden: repo?.hidden.join('\n') ?? '',
		access: (repo?.public ? 'public' : repo?.githubApp && connected ? 'app' : 'token') as 'public' | 'token' | 'app',
		workflowApp: connected && !!repo?.changes?.githubApp,
		enabled: !!repo?.changes,
		changeBranch: repo?.changes?.branch ?? repo?.branch ?? 'main',
		workflow: repo?.changes?.workflow ?? '',
		paths: repo?.changes?.paths.join('\n') ?? '',
		workflowToken: '',
		credential: empty()
	});
	const draft = form(
		untrack(() => valuesOf(original)),
		async ({ credential, hidden, access, enabled, changeBranch, workflow, paths, workflowToken, workflowApp, ...fields }) => {
			const body: RepositoryInput = {
				...fields,
				hidden: hidden
					.split('\n')
					.map((line) => line.trim())
					.filter(Boolean)
			};
			if (enter) {
				const { token, username, privateKey, knownHosts } = credential;
				if (ssh) {
					if (!privateKey.trim()) throw invalid('credential.privateKey', 'Enter a private key.');
					if (!knownHosts.trim()) throw invalid('credential.knownHosts', 'Enter the host keys.');
					body.credential = { privateKey, knownHosts };
				} else if (access === 'app') {
					body.credential = { githubApp: true };
				} else if (access === 'public') {
					body.public = true;
				} else {
					if (!token.trim()) throw invalid('credential.token', 'Enter a token.');
					body.credential = { token, username };
				}
			}
			if (enabled) {
				if (!workflowApp && !workflowToken.trim() && (!original?.changes || original.changes.githubApp || changed))
					throw invalid('changes.token', 'Enter a workflow token for this address.');
				body.changes = {
					branch: changeBranch,
					workflow,
					paths: paths
						.split('\n')
						.map((line) => line.trim())
						.filter(Boolean),
					...(workflowApp ? { githubApp: true } : workflowToken.trim() && { token: workflowToken })
				};
			}
			if (original) onsaved(await change(original, body), false);
			else onsaved(await call(api.POST('/api/v1/repositories', { body })), true);
		}
	);
	async function change({ id, version }: Loaded, body: RepositoryInput) {
		try {
			return await call(api.PUT('/api/v1/repositories/{id}', { params: { path: { id }, header: ifMatch(version) }, body }));
		} catch (error) {
			if (!(error instanceof ApiError) || error.status !== 409) throw error;
			await repository!.refresh();
			// The server also refuses for other reasons, which it says itself.
			if (!newer) throw error;
			theirs = undefined;
			throw new ApiError(
				409,
				'Someone else changed this repository meanwhile, so nothing was saved. Load it again to see it as it is now. What you typed stays.',
				{},
				{ cause: error }
			);
		}
	}

	const labels = {
		name: 'Name',
		branch: 'Branch',
		url: 'Address',
		access: 'Credential',
		description: "What's in it",
		hidden: 'Hidden files',
		enabled: 'Proposed changes',
		changeBranch: 'Change branch',
		workflow: 'Workflow file',
		workflowApp: 'Workflow credential',
		paths: 'Allowed paths'
	};
	/** What someone else has changed, once that's loaded. `replaced` is where the person typed something else. */
	let theirs = $state.raw<{ label: string; now: string; replaced: boolean }[]>();
	let news = $state<HTMLElement>();
	/** Bases the form on the repository as it is now. Whatever the person didn't touch follows it. */
	function loadAgain() {
		const was = valuesOf(original);
		const now = valuesOf(repository!.data);
		const mine = $state.snapshot(draft.values);
		// A credential stays with the address it was typed for, so it can't end up at another one.
		const signIn = replacing || mine.url !== was.url || mine.access !== was.access;
		const keepAddress = signIn || !!mine.workflowToken;
		const typedToken = !mine.workflowApp && !!mine.workflowToken;
		const next = { ...now, workflowToken: mine.workflowToken, ...(signIn && { credential: mine.credential }) };
		theirs = (Object.keys(labels) as (keyof typeof labels)[]).flatMap((field) => {
			const typed =
				field === 'url'
					? keepAddress
					: field === 'access'
						? signIn
						: mine[field] !== was[field] || (field === 'workflowApp' && typedToken);
			if (typed) Object.assign(next, { [field]: mine[field] });
			if (now[field] === was[field] || (field === 'changeBranch' && !now.enabled && !was.enabled)) return [];
			const text = {
				...now,
				workflowApp: now.workflowApp ? 'The GitHub App' : 'A token',
				enabled: now.enabled ? 'On' : 'Off',
				access: now.access === 'public' ? "No sign-in, it's public" : 'Saved',
				hidden: now.hidden.replaceAll('\n', ', ')
			}[field];
			// Two credentials look the same here.
			const replaced = next[field] !== now[field] || (field === 'access' && signIn && now.access === 'token');
			return [{ label: labels[field], now: text || 'Empty', replaced }];
		});
		const tokenMayHaveChanged = was.enabled && now.enabled && !now.workflowApp && (mine.workflowToken || !theirs.length);
		// Only the version tells that a credential was replaced, and not when something else changed too.
		if (was.access === 'token' && now.access === 'token' && !repository!.data!.managed && (signIn || !theirs.length))
			theirs.push({
				label: labels.access,
				now: theirs.length || tokenMayHaveChanged ? 'Perhaps a new one' : 'A new one',
				replaced: signIn
			});
		if (tokenMayHaveChanged) theirs.push({ label: 'Workflow token', now: 'Perhaps a new one', replaced: !!mine.workflowToken });
		original = repository!.data;
		replacing = signIn;
		draft.reset(next);
	}
	$effect(() => {
		if (!theirs) return;
		focusIfLost(() => news);
		news?.scrollIntoView({ block: 'nearest' }); // What saving replaces is at its end.
	});

	const changed = $derived(original && draft.values.url !== original.url);
	const enter = $derived(!original || original.public || changed || replacing);
	const ssh = $derived(/^ssh:\/\//i.test(draft.values.url));
	const scan = $derived.by(() => {
		try {
			const { hostname, port } = new URL(draft.values.url);
			if (/^[a-z0-9][a-z0-9.-]*$/i.test(hostname) || /^\[[a-f0-9:]+\]$/i.test(hostname))
				return 'ssh-keyscan ' + (port ? '-p ' + port + ' ' : '') + hostname.replace(/[\[\]]/g, '');
		} catch {
			/* Still typing the address. */
		}
		return 'ssh-keyscan <host>';
	});
</script>

<Form of={draft} submit={original ? 'Save repository' : 'Save and test'} ondone={onclose} oncancel={onclose}>
	<div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
		<Field name="name" label="Name" help="Use lowercase letters, numbers and hyphens.">
			<Input bind:value={draft.values.name} maxlength={64} />
		</Field>
		<Field name="branch" label="Branch"><Input mono bind:value={draft.values.branch} /></Field>
	</div>
	<Field
		name="url"
		label="Address"
		class="wrap-anywhere"
		help="Use HTTPS or SSH, for example ssh://git@example.com/team/deploy.git."
	>
		<Input
			type="url"
			mono
			placeholder="https://git.example.com/team/deploy.git"
			bind:value={
				() => draft.values.url,
				(value) => {
					draft.values.url = String(value ?? '');
					draft.values.credential = empty();
					draft.values.workflowToken = '';
					// Back at the saved address, a choice made for another one is over.
					if (draft.values.url === original?.url) draft.values.access = valuesOf(original).access;
				}
			}
		/>
	</Field>
	<Field name="description" label="What's in it?" optional help="Tell the responder when to look here.">
		<Textarea rows={2} placeholder="Deployment files for Photos and its database." bind:value={draft.values.description} />
	</Field>
	<Field group name="credential" label="Credential">
		{#if enter}
			<div bind:this={controls} class="space-y-3">
				{#if changed && !original?.public}
					<p role="status">The address changed, and the saved credential is only for the old one.</p>
				{/if}
				{#if ssh}
					<Field name="credential.privateKey" label="Private key" help="Use a deploy key with read-only access.">
						<Textarea rows={3} mono spellcheck={false} autocomplete="off" bind:value={draft.values.credential.privateKey} />
					</Field>
					<Field name="credential.knownHosts" label="Host keys (known_hosts)">
						<Textarea rows={2} mono spellcheck={false} bind:value={draft.values.credential.knownHosts} />
						{#snippet help()}Run <code class="wrap-anywhere">{scan}</code>. Compare the keys with those the host publishes before
							pasting the matching lines here.{/snippet}
					</Field>
				{:else}
					<Choice
						bind:value={draft.values.access}
						options={[
							...(advice ? [{ value: 'app' as const, label: 'The GitHub App', help: advice.read }] : []),
							{ value: 'token', label: 'A token', help: 'For a private repository.' },
							{
								value: 'public',
								label: "No sign-in, it's public",
								help: `Anyone can read it. Firstline sends no credential${original && !original.public ? ', and deletes the saved one' : ''}.`
							}
						]}
					/>
					{#if draft.values.access === 'token'}
						<Field name="credential.token" label="Token" help="Use a token with read-only access to this repository.">
							<PasswordInput autocomplete="new-password" bind:value={draft.values.credential.token} />
						</Field>
						<Field name="credential.username" label="Username" optional>
							<Input autocomplete="off" bind:value={draft.values.credential.username} />
						</Field>
					{/if}
				{/if}
			</div>
		{:else}
			<p class="mb-2 text-ink-2">
				{original?.githubApp ? 'This address uses the GitHub App.' : 'A credential is saved for this address.'}
			</p>
			<Button size="small" onclick={replaceCredential}>Change credential</Button>
		{/if}
	</Field>
	<Field
		name="hidden"
		label="Hidden files"
		optional
		help="One pattern per line. Firstline always hides files matching .env, .env.*, *.pem, *.key or id_*."
	>
		<Textarea rows={2} mono placeholder="secrets/*" bind:value={draft.values.hidden} />
	</Field>

	<Switch label="Let the responder propose changes" bind:checked={draft.values.enabled} />
	{#if draft.values.enabled}
		<p>
			The repository needs a <a
				class="link"
				href="https://github.com/zackpollard/firstline/blob/main/docs/responder.md#what-the-repositorys-workflow-must-do"
			>
				workflow to check and apply approved changes
			</a>.
		</p>
		<div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
			<Field name="changes.branch" label="Branch for changes"><Input mono bind:value={draft.values.changeBranch} /></Field>
			<Field name="changes.workflow" label="Workflow file name">
				<Input mono placeholder="apply.yml" bind:value={draft.values.workflow} />
			</Field>
		</div>
		<Field
			name="changes.paths"
			label="Allowed paths"
			help="One pattern per line. A star matches within one directory. Hidden files stay hidden."
		>
			<Textarea mono rows={2} placeholder="apps/*/compose.yaml" bind:value={draft.values.paths} />
		</Field>
		{#if advice}<Field group name="changes.githubApp" label="Workflow credential">
				<Choice
					bind:value={draft.values.workflowApp}
					options={[
						{ value: true, label: 'The GitHub App', help: advice.change },
						{ value: false, label: 'A workflow token' }
					]}
				/>
			</Field>{/if}
		{#if !draft.values.workflowApp}
			<Field
				name="changes.token"
				label="Workflow token"
				optional={!!original?.changes && !original.changes.githubApp && !changed}
				help="Firstline only needs permission to start workflows and read their results. The workflow writes the files."
			>
				<Input type="password" autocomplete="new-password" bind:value={draft.values.workflowToken} />
			</Field>
			{#if original?.changes && !original.changes.githubApp}<p class="text-ink-2" role="status">
					{changed ? 'The address changed. Enter a new workflow token.' : 'Leave this blank to keep the saved workflow token.'}
				</p>{/if}
		{/if}
	{/if}
	{#if theirs}
		<div bind:this={news} tabindex="-1" class="outline-none">
			<Notice live tone="warn" title="This is the repository as it is now, with what you typed">
				{#if theirs.length}
					Someone else changed:
					<ul class="mt-1 list-disc space-y-1 pl-5 wrap-anywhere">
						{#each theirs as { label, now, replaced } (label)}
							<li>
								{label}: <span class="whitespace-pre-line text-ink">{visible(now)}</span>
								{#if replaced}<span class="block font-semibold text-ink">Saving replaces this with yours.</span>{/if}
							</li>
						{/each}
					</ul>
				{/if}
			</Notice>
		</div>
	{/if}
	{#snippet actions()}
		{#if newer && draft.message}
			<!-- On a phone it would be below the message that mentions it, out of sight. -->
			<div {@attach (node) => node.scrollIntoView({ block: 'nearest' })}>
				<Button onclick={loadAgain}>Load it again</Button>
			</div>
		{/if}
	{/snippet}
</Form>
