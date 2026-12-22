<!-- The engine the responder runs on, and the three things it takes: installed, signed in, tested. -->
<script lang="ts">
	import { can, choices, missing, providerOf, providers, spoken } from '#lib/config/catalog.ts';
	import Download from '@lucide/svelte/icons/download';
	import KeyRound from '@lucide/svelte/icons/key-round';
	import type { Snippet } from 'svelte';
	import { api, ApiError, call, type ResponderSettings, type ResponderStatus } from '#lib/api/index.ts';
	import type { Resource } from '#lib/data/index.ts';
	import { listed, visible } from '#lib/format.ts';
	import { adminsOnly, cantSave, saveSettings } from '#lib/people/settings.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		Choice,
		CodeBlock,
		Dialog,
		Field,
		Form,
		form,
		Glyph,
		LogBlock,
		Markdown,
		Notice,
		PasswordInput,
		Section,
		toast
	} from '#lib/ui/index.ts';
	import { signInResult } from './sign-in.ts';

	interface Props {
		responder: Resource<ResponderStatus>;
		status: ResponderStatus;
		settings: ResponderSettings;
	}
	let { responder, status, settings }: Props = $props();

	const admin = $derived(session.can('admin'));
	const engine = $derived(status.engines.find((e) => e.name === settings.engine));
	const options = choices<ResponderSettings['engine']>('engines');
	const provider = $derived(providerOf('engines', settings.engine));
	const needsInstall = $derived(can(provider, 'install'));
	const signIn = $derived(provider?.display.signIn);
	const accountName = $derived(signIn?.account?.name ?? 'an account');
	/** The engines that a key entered for this one is for. */
	const keyIsFor = $derived(providers('engines').filter((e) => e.display.signIn?.key.secret === signIn?.key.secret));
	const both = options.length === 2;

	// The installer runs for a minute or two on the server, which publishes nothing about it yet.
	$effect(() => {
		if (!engine?.installing) return;
		const timer = setInterval(() => void responder.refresh(), 2_000);
		return () => clearInterval(timer);
	});

	async function install() {
		// Every engine that has to be installed has this route, and the types only know the ones of today.
		await call(api.POST(`/api/v1/responder/${settings.engine}/install` as '/api/v1/responder/claude-code/install'));
		await responder.refresh();
	}

	let account = $state(false);
	let entering = $state(false);
	const key = form({ value: '' }, async ({ value }) => {
		const name = signIn!.key.secret;
		await call(api.PUT('/api/v1/secrets/{name}', { params: { path: { name } }, body: { value: value.trim() } }));
		await responder.refresh();
		toast.ok('API key stored. Test it to be sure it works.');
	});

	async function checkSignIn() {
		await responder.refresh();
		if (responder.error) throw responder.error;
		const { ok, text } = signInResult(
			responder.data?.engines.find((e) => e.name === settings.engine),
			provider?.name ?? settings.engine,
			accountName
		);
		if (ok) toast.ok(text);
		else toast.error(text);
	}

	let reply = $state<string>();
	let failed = $state<string>();
	async function test() {
		reply = failed = undefined;
		try {
			({ reply } = await call(api.POST('/api/v1/responder/test')));
		} catch (error) {
			if (!(error instanceof ApiError) || error.status !== 422) throw error;
			failed = error.message;
		}
		await responder.refresh();
	}

	async function use(name: ResponderSettings['engine']) {
		reply = failed = undefined;
		await saveSettings('responder', { engine: name });
		await responder.refresh();
		toast.ok(`The responder runs on ${spoken(name)} now.`);
	}
	const signedInWith = $derived(engine?.signInMethod === 'account' ? accountName : 'an API key');
</script>

{#snippet step(done: boolean, title: string, body: Snippet)}
	<li class="grid grid-cols-[1.75rem_1fr] gap-x-3 py-4">
		<Glyph shape={done ? 'ok' : 'step0'} class={`mt-1 text-lg ${done ? 'text-ok' : 'text-idle'}`} />
		<div class="min-w-0">
			<h3 class="text-lg">
				{title}{#if done}<span class="sr-only">, done</span>{/if}
			</h3>
			{@render body()}
		</div>
	</li>
{/snippet}

{#snippet installing()}
	{#if engine?.installing}
		<p class="text-ink-2" role="status">
			Downloading and checking it. This takes a minute or two, and goes on if you leave this page.
		</p>
	{:else if engine?.installed}
		<p class="text-ink-2">{engine.title} {engine.version} is {provider?.display.install?.after ?? 'installed'}.</p>
	{:else}
		<Markdown text={provider?.display.install?.before ?? ''} class="max-w-prose text-ink-2" />
	{/if}
	{#if engine?.installLog && (engine.installing || !engine.installed)}
		<div class="mt-3"><LogBlock text={engine.installLog} label="What the installer says" lines={8} /></div>
	{/if}
	{#if admin && !engine?.installing}
		<div class="mt-3">
			{#if engine?.installed}<Button size="small" icon={Download} onclick={install}>Install it again</Button>
			{:else}<Button look="primary" icon={Download} onclick={install}>Install {provider?.name}</Button>{/if}
		</div>
	{/if}
{/snippet}

{#snippet signingIn()}
	{#if engine?.signedIn}<p class="text-ink-2">Signed in with {signedInWith}.</p>
	{:else}<p class="max-w-prose text-ink-2">{signIn?.help}</p>{/if}
	{#if admin}
		<div class="mt-3 flex flex-wrap gap-2.5">
			<Button
				size={engine?.signedIn ? 'small' : 'normal'}
				icon={KeyRound}
				onclick={() => ((key.reset({ value: '' }), (entering = true)), undefined)}
			>
				{engine?.signInMethod === 'api_key' ? 'Replace the API key' : 'Enter an API key'}
			</Button>
			{#if signIn?.account}
				<Button
					size={engine?.signedIn ? 'small' : 'normal'}
					blocked={!engine?.installed && `Install ${provider?.name} first`}
					aria-expanded={account}
					onclick={() => void (account = !account)}
				>
					Use {accountName}
				</Button>
			{/if}
		</div>
		{#if account && signIn?.account && engine?.loginCommandHint}
			<div class="mt-4 max-w-2xl space-y-3">
				<p>{signIn.account.before}</p>
				<CodeBlock code={engine.loginCommandHint} label="Sign-in command" />
				<p class="text-ink-2">
					{signIn.account.after}
					{#if engine.signInMethod === 'api_key'}While an API key is stored, the key is used and not the account.{/if}
				</p>
				<Button size="small" onclick={checkSignIn}>Check if it worked</Button>
			</div>
		{/if}
	{/if}
{/snippet}

{#snippet testing()}
	<p class="text-ink-2">Asks {spoken(settings.engine)} for one short reply with the model you chose. It costs next to nothing.</p>
	{#if admin}
		<div class="mt-3">
			<Button size="small" onclick={test} blocked={!engine?.installed ? 'Install it first' : !engine.signedIn && 'Sign in first'}>
				Ask for a test reply
			</Button>
		</div>
	{/if}
	<div aria-live="polite">
		{#if reply !== undefined}
			<blockquote class="mt-3 max-w-prose border-l-3 border-ok pl-3.5">
				<p class="whitespace-pre-line">{visible(reply)}</p>
				<p class="mt-0.5 text-sm text-ink-2">It answered, so it's ready for incidents.</p>
			</blockquote>
		{:else if failed}
			<Notice tone="bad" class="mt-3" title="It didn't answer">{visible(failed)}</Notice>
		{/if}
	</div>
{/snippet}

<Section title="Engine" help="What does the thinking. {both ? 'Both' : 'All of them'} use the same tools, rules and log.">
	{#if !cantSave('responder')}
		<fieldset class="max-w-2xl">
			<legend class="sr-only">Engine</legend>
			<Choice bind:value={() => settings.engine, (name) => void use(name).catch(toast.error.bind(toast))} {options} />
		</fieldset>
	{:else}<p>It runs on {spoken(settings.engine)}.</p>{/if}
	{#if engine}
		<ol class="mt-2 divide-y divide-line">
			{#if needsInstall}{@render step(
					engine.installed && !engine.installing,
					engine.installing ? 'Installing' : engine.installed ? 'Installed' : 'Install it',
					installing
				)}{/if}
			{#if signIn}{@render step(engine.signedIn, engine.signedIn ? 'Signed in' : 'Sign in', signingIn)}{/if}
			{@render step(reply !== undefined, 'Test it', testing)}
		</ol>
		{#if engine.problem}<Notice tone="bad" title="It has a problem">{visible(engine.problem)}</Notice>{/if}
	{:else}
		<Notice tone="bad" class="mt-4">{missing('engines', settings.engine)} Choose another one.</Notice>
	{/if}
</Section>

<Dialog bind:open={entering} title={engine?.signInMethod === 'api_key' ? 'Replace the API key' : 'Enter an API key'}>
	<Form
		of={key}
		submit="Store API key"
		blocked={adminsOnly()}
		ondone={() => (entering = false)}
		oncancel={() => (entering = false)}
	>
		<Field name="value" label={signIn?.key.label ?? 'API key'} help={signIn?.key.help}>
			<PasswordInput bind:value={key.values.value} autocomplete="off" />
		</Field>
		<p class="text-ink-2">
			It's stored encrypted as the secret <code class="font-mono text-sm">{signIn?.key.secret}</code>, and never shown again.
			{#if keyIsFor.length > 1}{both ? 'Both engines' : listed(keyIsFor.map((e) => e.name))} use it.{/if}
		</p>
	</Form>
</Dialog>
