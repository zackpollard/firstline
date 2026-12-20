<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, call } from '#lib/api/index.ts';
	import { safeNext } from '#lib/session.svelte.ts';
	import { Button, Field, form, Form, Input, Notice, PasswordInput } from '#lib/ui/index.ts';
	import { signInProblem } from './errors.ts';

	let { data } = $props();

	const next = $derived(safeNext(page.url.searchParams.get('next')));
	const problem = $derived(signInProblem(page.url.searchParams.get('error')));
	const ssoHref = $derived(`/api/v1/auth/oidc/start?${new URLSearchParams({ next })}`);

	const login = form({ email: '', password: '' }, async (values) => {
		await call(api.POST('/api/v1/auth/login', { body: values }));
		await goto(next, { replace: true });
	});
</script>

<svelte:head><title>Sign in · Firstline</title></svelte:head>

<h1 class="text-4xl">Sign in to Firstline</h1>

{#if problem}<Notice tone="bad" live class="mt-6">{problem}</Notice>{/if}

{#if data.options.oidc}
	<!-- A full page load: the server sends people on to the provider. -->
	<Button look={data.options.password ? 'plain' : 'primary'} href={ssoHref} data-sveltekit-reload class="mt-8 w-full">
		Continue with {data.options.oidcName}
	</Button>
{/if}

{#if data.options.password}
	{#if data.options.oidc}
		<p
			class="my-6 flex items-center gap-4 text-ink-2 before:h-px before:flex-1 before:bg-line after:h-px after:flex-1 after:bg-line"
		>
			or with a password
		</p>
	{/if}
	<Form of={login} submit="Sign in" class={data.options.oidc ? '' : 'mt-8'}>
		<Field name="email" label="Email"><Input type="email" autocomplete="username" bind:value={login.values.email} /></Field>
		<Field name="password" label="Password">
			<PasswordInput autocomplete="current-password" bind:value={login.values.password} />
		</Field>
	</Form>
{/if}
