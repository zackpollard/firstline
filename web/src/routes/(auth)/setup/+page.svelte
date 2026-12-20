<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, call } from '#lib/api/index.ts';
	import { Field, form, Form, Input, localTimezone, PasswordInput, TimezoneSelect } from '#lib/ui/index.ts';

	const given = page.url.searchParams.get('token') ?? '';
	const account = form({ token: given, name: '', email: '', password: '', timezone: localTimezone }, async (values) => {
		await call(api.POST('/api/v1/auth/setup', { body: values }));
		await goto(resolve(''), { replace: true });
	});

	// The token is a credential, so it doesn't stay in the address bar and the history.
	onMount(() => {
		if (given) void goto(resolve('setup'), { replace: true, shallow: true });
	});
</script>

<svelte:head><title>Set up · Firstline</title></svelte:head>

<h1 class="text-4xl">Set up Firstline</h1>
<p class="mt-3 text-ink-2">Create the first admin account. You can add other people once you're in.</p>

<Form of={account} submit="Create account" class="mt-8">
	{#if !given || account.errors['token']}
		<Field
			name="token"
			label="Setup token"
			help="Firstline wrote it to its log when it started. If you set FIRSTLINE_SETUP_TOKEN, it's that."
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
