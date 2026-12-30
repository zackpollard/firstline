<!-- How someone signs in: their password, and the link to the single sign-on provider. -->
<script lang="ts">
	import { refreshAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, call, type User } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Field, Form, form, Glyph, invalid, PasswordInput, toast } from '#lib/ui/index.ts';

	let { user, onchanged }: { user: User; onchanged: () => Promise<unknown> } = $props();

	const signIn = resource((signal) => call(api.GET('/api/v1/auth/options', { signal })));
	const linkHref = `/api/v1/auth/oidc/start?${new URLSearchParams({ link: '1', next: resolve('me') })}`;

	// Open at once after signing in again for it, and for an admin who comes from People.
	let open = $state(page.url.hash === '#password');
	/** A first password is a new way in. Changing one takes the current one instead. */
	function start() {
		if (user.hasPassword || session.fresh) open = true;
		else session.signInFor('#password');
	}
	function link(event: MouseEvent) {
		if (session.fresh) return;
		event.preventDefault();
		session.signInFor();
	}
	const password = form({ current: '', next: '', again: '' }, async ({ current, next, again }) => {
		if (next !== again) throw invalid('again', "This isn't the same as the new password.");
		await call(api.POST('/api/v1/me/password', { body: { current, next } }));
		await Promise.all([refreshAll(), onchanged()]);
		toast.ok(
			user.hasPassword ? 'Password changed. Other browsers have to sign in again.' : 'You can sign in with your password now.'
		);
		password.reset({ current: '', next: '', again: '' });
	});
</script>

<div class="divide-y divide-line border-y border-line">
	<div id="password" class="py-4">
		<div class="flex flex-wrap items-center justify-between gap-x-6 gap-y-2">
			<div>
				<h3 class="font-sans! text-base font-semibold!">Password</h3>
				<p class="text-ink-2">
					{user.hasPassword ? 'You sign in with your email address and a password.' : "You don't have one."}
				</p>
			</div>
			{#if !open}<Button onclick={start}>
					{user.hasPassword ? 'Change password' : 'Set a password'}
				</Button>{/if}
		</div>
		{#if open}
			<Form
				of={password}
				submit={user.hasPassword ? 'Change password' : 'Set password'}
				ondone={() => (open = false)}
				oncancel={() => (open = false)}
				class="mt-5 max-w-md"
			>
				<input type="text" name="username" autocomplete="username" value={user.email} hidden readonly />
				{#if user.hasPassword}
					<Field name="current" label="Current password">
						<PasswordInput autocomplete="current-password" bind:value={password.values.current} />
					</Field>
				{/if}
				<Field name="next" label="New password" help="At least 12 characters. A few random words work well.">
					<PasswordInput autocomplete="new-password" bind:value={password.values.next} />
				</Field>
				<Field name="again" label="New password again">
					<PasswordInput autocomplete="new-password" bind:value={password.values.again} />
				</Field>
			</Form>
		{/if}
	</div>
	{#if signIn.data?.oidc || user.ssoLinked}
		<div class="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 py-4">
			<div>
				<h3 class="font-sans! text-base font-semibold!">{signIn.data?.oidcName || 'Single sign-on'}</h3>
				<p class="flex items-center gap-1.5 text-ink-2">
					{#if user.ssoLinked}<Glyph shape="ok" class="text-ok" />Linked. {user.managed
							? ''
							: 'Only an admin can remove the link.'}
					{:else if user.managed}Your account comes from the config files, so it can't be linked by hand.
					{:else}Link your account there to sign in without a password.{/if}
				</p>
			</div>
			{#if !user.ssoLinked && !user.managed}<Button href={linkHref} onclick={link}>Link my account</Button>{/if}
		</div>
	{/if}
</div>
