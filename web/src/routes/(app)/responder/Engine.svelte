<!-- The engine the responder runs on, and the three things it takes: installed, signed in, tested. -->
<script lang="ts">
	import Download from '@lucide/svelte/icons/download';
	import KeyRound from '@lucide/svelte/icons/key-round';
	import type { Snippet } from 'svelte';
	import { api, ApiError, call, type ResponderSettings, type ResponderStatus } from '#lib/api/index.ts';
	import type { Resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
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

	const KEY = 'anthropic_api_key';
	const admin = $derived(session.can('admin'));
	const engine = $derived(status.engines.find((e) => e.name === settings.engine));
	/** For the middle of a sentence. */
	const called = { 'claude-code': 'Claude Code', anthropic: 'the Anthropic API' };
	const needsInstall = $derived(settings.engine === 'claude-code');

	// The installer runs for a minute or two on the server, which publishes nothing about it yet.
	$effect(() => {
		if (!engine?.installing) return;
		const timer = setInterval(() => void responder.refresh(), 2_000);
		return () => clearInterval(timer);
	});

	async function install() {
		await call(api.POST('/api/v1/responder/claude-code/install'));
		await responder.refresh();
	}

	let account = $state(false);
	let entering = $state(false);
	const key = form({ value: '' }, async ({ value }) => {
		await call(api.PUT('/api/v1/secrets/{name}', { params: { path: { name: KEY } }, body: { value: value.trim() } }));
		await responder.refresh();
		toast.ok('API key stored. Test it to be sure it works.');
	});

	async function checkSignIn() {
		await responder.refresh();
		if (responder.error) throw responder.error;
		const { ok, text } = signInResult(responder.data?.engines.find((e) => e.name === 'claude-code'));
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
		toast.ok(`The responder runs on ${called[name]} now.`);
	}
	const signedInWith = $derived(engine?.signInMethod === 'account' ? 'a Claude account' : 'an API key');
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
		<p class="text-ink-2">{engine.title} {engine.version} is installed, exactly as Anthropic publishes it.</p>
	{:else}
		<p class="max-w-prose text-ink-2">
			Firstline runs Anthropic's own installer and keeps the program with its data. By installing it you accept
			<a class="link" href="https://www.anthropic.com/legal/commercial-terms" target="_blank" rel="noopener noreferrer">
				Anthropic's terms
			</a>.
		</p>
	{/if}
	{#if engine?.installLog && (engine.installing || !engine.installed)}
		<div class="mt-3"><LogBlock text={engine.installLog} label="What the installer says" lines={8} /></div>
	{/if}
	{#if admin && !engine?.installing}
		<div class="mt-3">
			{#if engine?.installed}<Button size="small" icon={Download} onclick={install}>Install it again</Button>
			{:else}<Button look="primary" icon={Download} onclick={install}>Install Claude Code</Button>{/if}
		</div>
	{/if}
{/snippet}

{#snippet signingIn()}
	{#if engine?.signedIn}<p class="text-ink-2">Signed in with {signedInWith}.</p>
	{:else}<p class="max-w-prose text-ink-2">
			{#if needsInstall}Use an API key, which suits a responder that works day and night, or your own Claude account, whose limits
				are meant for one person.{:else}It needs an API key from the Anthropic Console.{/if}
		</p>{/if}
	{#if admin}
		<div class="mt-3 flex flex-wrap gap-2.5">
			<Button
				size={engine?.signedIn ? 'small' : 'normal'}
				icon={KeyRound}
				onclick={() => ((key.reset({ value: '' }), (entering = true)), undefined)}
			>
				{engine?.signInMethod === 'api_key' ? 'Replace the API key' : 'Enter an API key'}
			</Button>
			{#if needsInstall}
				<Button
					size={engine?.signedIn ? 'small' : 'normal'}
					blocked={!engine?.installed && 'Install Claude Code first'}
					aria-expanded={account}
					onclick={() => void (account = !account)}
				>
					Use a Claude account
				</Button>
			{/if}
		</div>
		{#if account && needsInstall && engine?.loginCommandHint}
			<div class="mt-4 max-w-2xl space-y-3">
				<p>On the machine Firstline runs on, run this with the name of its container. It starts Claude Code's own sign-in.</p>
				<CodeBlock code={engine.loginCommandHint} label="Sign-in command" />
				<p class="text-ink-2">
					Open the address it prints, sign in, and paste back the code. Firstline never sees your password or the account's
					tokens.
					{#if engine.signInMethod === 'api_key'}While an API key is stored, the key is used and not the account.{/if}
				</p>
				<Button size="small" onclick={checkSignIn}>Check if it worked</Button>
			</div>
		{/if}
	{/if}
{/snippet}

{#snippet testing()}
	<p class="text-ink-2">Asks {called[settings.engine]} for one short reply with the model you chose. It costs next to nothing.</p>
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

<Section title="Engine" help="What does the thinking. Both use the same tools, rules and log.">
	{#if !cantSave('responder')}
		<fieldset class="max-w-2xl">
			<legend class="sr-only">Engine</legend>
			<Choice
				bind:value={() => settings.engine, (name) => void use(name).catch(toast.error.bind(toast))}
				options={[
					{
						value: 'claude-code',
						label: 'Claude Code',
						help: "Anthropic's own program, run inside Firstline. Works with an API key or a Claude account."
					},
					{
						value: 'anthropic',
						label: 'Anthropic API',
						help: 'Firstline talks to the API itself. Nothing to install, and it needs an API key.'
					}
				]}
			/>
		</fieldset>
	{:else}<p>It runs on {called[settings.engine]}.</p>{/if}
	{#if engine}
		<ol class="mt-2 divide-y divide-line">
			{#if needsInstall}{@render step(
					engine.installed && !engine.installing,
					engine.installing ? 'Installing' : engine.installed ? 'Installed' : 'Install it',
					installing
				)}{/if}
			{@render step(engine.signedIn, engine.signedIn ? 'Signed in' : 'Sign in', signingIn)}
			{@render step(reply !== undefined, 'Test it', testing)}
		</ol>
		{#if engine.problem}<Notice tone="bad" title="It has a problem">{visible(engine.problem)}</Notice>{/if}
	{:else}
		<Notice tone="bad" class="mt-4">This version of Firstline has no engine called {settings.engine}. Choose another one.</Notice>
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
		<Field name="value" label="Anthropic API key" help="Make one at platform.claude.com, under API keys. It starts with sk-ant-.">
			<PasswordInput bind:value={key.values.value} autocomplete="off" />
		</Field>
		<p class="text-ink-2">
			It's stored encrypted as the secret <code class="font-mono text-sm">{KEY}</code>, and never shown again. Both engines use
			it.
		</p>
	</Form>
</Dialog>
