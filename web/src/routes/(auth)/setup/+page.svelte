<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, ApiError, call } from '#lib/api/index.ts';
	import { Button, Field, form, Form, Input, localTimezone, PasswordInput, TimezoneSelect } from '#lib/ui/index.ts';

	let { data } = $props();

	const given = page.url.searchParams.get('token') ?? '';
	/** The link from the log has the token already. It's asked for when there's none, or when that one was wrong. */
	let asking = $state(!given);
	const account = form({ token: given, name: '', email: '', password: '', timezone: localTimezone }, async (values) => {
		try {
			await call(api.POST('/api/v1/auth/setup', { body: values }));
		} catch (error) {
			if (error instanceof ApiError && error.fields['token']) asking = true;
			throw error;
		}
		await goto(resolve(''), { replace: true });
	});
	const ssoHref = `/api/v1/auth/oidc/start?${new URLSearchParams({ next: resolve('') })}`;

	// The token is a credential, so it doesn't stay in the address bar and the history.
	onMount(() => {
		if (given) void goto(resolve('setup'), { replace: true, shallow: true });
	});
</script>

<svelte:head><title>Set up · Firstline</title></svelte:head>

<h1 class="text-4xl">Set up Firstline</h1>
<p class="mt-3 text-ink-2">
	No admin can sign in here yet, so this makes an account that can. You can add other people once you're in.
</p>

{#if data.options.oidc}
	<!-- A full page load: the server sends people on to the provider. -->
	<Button href={ssoHref} data-sveltekit-reload class="mt-8 w-full">Continue with {data.options.oidcName}</Button>
	<p class="mt-2 text-sm text-ink-2">You become an admin this way only if your account there is in the admin group.</p>
	<p
		class="mt-6 flex items-center gap-4 text-ink-2 before:h-px before:flex-1 before:bg-line after:h-px after:flex-1 after:bg-line"
	>
		or make an account here
	</p>
{/if}

<Form of={account} submit="Create account" class="mt-8">
	{#if asking}
		<Field
			name="token"
			label="Setup token"
			help={account.problem('token')
				? undefined
				: "Firstline wrote it to its log when it started. If you set FIRSTLINE_SETUP_TOKEN, it's that."}
		>
			<Input mono autocomplete="off" bind:value={account.values.token} />
		</Field>
	{/if}
	<Field name="name" label="Your name"><Input autocomplete="name" bind:value={account.values.name} /></Field>
	<Field name="email" label="Email"><Input type="email" autocomplete="username" bind:value={account.values.email} /></Field>
	<Field name="password" label="Password" help="At least 12 characters. A few unrelated words work well.">
		<PasswordInput autocomplete="new-password" bind:value={account.values.password} />
	</Field>
	<Field name="timezone" label="Time zone" help="Used for your working hours, which decide when you can be paged.">
		<TimezoneSelect bind:value={account.values.timezone} />
	</Field>
</Form>
<p class="mt-8 border-t border-line pt-4 text-ink-2">
	Do you have an account already? <a href="{resolve('login')}?existing" class="link">Sign in with it</a>
</p>
