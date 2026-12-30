<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, call } from '#lib/api/index.ts';
	import NoPasskey from '#lib/parts/NoPasskey.svelte';
	import PasskeyPlace from '#lib/parts/PasskeyPlace.svelte';
	import { explainPasskey, missing, signInWithPasskey, usedHere } from '#lib/passkeys.ts';
	import { suggestHere } from '#lib/signing.svelte.ts';
	import { safeNext } from '#lib/session.svelte.ts';
	import { Button, Field, form, Form, Input, Notice, PasswordInput } from '#lib/ui/index.ts';
	import { signInProblem } from './errors.ts';

	let { data } = $props();

	const next = $derived(safeNext(page.url.searchParams.get('next')));
	/** For somebody who's signed in already, and wants to do something that takes a recent sign-in. */
	const again = $derived(page.url.searchParams.has('again'));
	const problem = $derived(signInProblem(page.url.searchParams.get('error')));
	const ssoHref = $derived(`/api/v1/auth/oidc/start?${new URLSearchParams({ next, ...(again && { again: '1' }) })}`);

	const login = form({ email: '', password: '' }, async (values) => {
		await call(api.POST('/api/v1/auth/login', { body: values }));
		await goto(next, { replace: true });
	});

	const offered = $derived(data.options.passkeys && !missing(data.options.passkeyAddress));
	/** Elsewhere most people would press it and find nothing, so there it's the last thing on the page. */
	const first = $derived(offered && usedHere());
	let failed = $state<string>();
	async function usePasskey() {
		failed = undefined;
		let elsewhere: boolean;
		try {
			({ elsewhere } = await signInWithPasskey());
		} catch (error) {
			failed = explainPasskey(error, "That didn't work. Try again, or sign in another way.");
			return;
		}
		await goto(next, { replace: true });
		if (elsewhere) await suggestHere();
	}
</script>

<svelte:head><title>{again ? 'Sign in again' : 'Sign in'} · Firstline</title></svelte:head>

{#if again}
	<h1 class="text-4xl">Sign in again to do this</h1>
	<p class="mt-4 text-ink-2">
		Setting a password, adding or removing a passkey, and changing who can sign in takes a sign-in from the last ten minutes. Then
		you go on where you were.
	</p>
{:else}
	<h1 class="text-4xl">Sign in to Firstline</h1>
{/if}

{#if problem}<Notice tone="bad" live class="mt-6">{problem}</Notice>{/if}

{#snippet passkey()}
	{#if first}<Button look="primary" onclick={usePasskey} class="mt-8 w-full">Use a passkey</Button>
	{:else}<Button look="quiet" onclick={usePasskey} class="mt-6 -ml-3.5">Sign in with a passkey</Button>{/if}
	{#if failed}
		<Notice tone="bad" live class="mt-4">{failed}</Notice>
		<div class="mt-4"><NoPasskey /></div>
	{/if}
{/snippet}

{#if first}{@render passkey()}{/if}

{#if data.options.oidc}
	<!-- A full page load: the server sends people on to the provider. -->
	<Button
		look={data.options.password || first ? 'plain' : 'primary'}
		href={ssoHref}
		data-sveltekit-reload
		class="{first ? 'mt-4' : 'mt-8'} w-full"
	>
		Continue with {data.options.oidcName}
	</Button>
{/if}

{#if data.options.password}
	{#if data.options.oidc || first}
		<p
			class="my-6 flex items-center gap-4 text-ink-2 before:h-px before:flex-1 before:bg-line after:h-px after:flex-1 after:bg-line"
		>
			or with a password
		</p>
	{/if}
	<Form of={login} submit="Sign in" look={first ? 'plain' : 'primary'} class={data.options.oidc || first ? '' : 'mt-8'}>
		<Field name="email" label="Email"><Input type="email" autocomplete="username" bind:value={login.values.email} /></Field>
		<Field name="password" label="Password">
			<PasswordInput autocomplete="current-password" bind:value={login.values.password} />
		</Field>
	</Form>
{/if}

{#if offered && !first}{@render passkey()}{/if}
{#if data.options.passkeys}<PasskeyPlace address={data.options.passkeyAddress} class="mt-4 text-sm text-ink-2" />{/if}

{#if again}<Button look="quiet" href={next.replace(/#.*/, '')} class="mt-6 -ml-3.5">Go back without signing in</Button>{/if}
