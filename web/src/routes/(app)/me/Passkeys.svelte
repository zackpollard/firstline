<!-- The passkeys someone signs in with. Adding and removing them takes a recent sign-in. -->
<script lang="ts">
	import KeyRound from '@lucide/svelte/icons/key-round';
	import { untrack } from 'svelte';
	import { goto, refreshAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, ApiError, call, type Passkey, type User } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { addPasskey, explainPasskey, missing, tellBrowser } from '#lib/passkeys.ts';
	import PasskeyPlace from '#lib/parts/PasskeyPlace.svelte';
	import { session } from '#lib/session.svelte.ts';
	import { Button, confirm, Dialog, Field, Form, form, Input, Loadable, Notice, Time, toast } from '#lib/ui/index.ts';
	import Approving from './Approving.svelte';

	let { user, onchanged }: { user: User; onchanged: () => Promise<unknown> } = $props();

	const signIn = resource((signal) => call(api.GET('/api/v1/auth/options', { signal })));
	const passkeys = resource((signal) => call(api.GET('/api/v1/me/passkeys', { signal })), {
		on: ['settings.changed']
	});
	const sso = $derived(signIn.data?.oidcName || 'your provider');
	const possible = $derived(signIn.data && !missing(signIn.data.passkeyAddress));

	let failed = $state<string>();
	async function add() {
		if (!session.trusted) return session.signInFor('#passkeys');
		failed = undefined;
		try {
			const added = await addPasskey(user);
			toast.ok(`Passkey added. It's called “${added.name}”.`);
			await Promise.all([passkeys.refresh(), refreshAll()]);
		} catch (error) {
			if (error instanceof ApiError && error.signInAgain) session.signInFor('#passkeys');
			else failed = explainPasskey(error, 'No passkey was added. Try again, or use another device or browser.');
		}
	}

	let renaming = $state(false);
	let renamed: Passkey;
	const name = form({ name: '' }, async (values) => {
		await call(api.PATCH('/api/v1/me/passkeys/{id}', { params: { path: { id: renamed.id } }, body: values }));
		await passkeys.refresh();
	});
	function rename(it: Passkey) {
		renamed = it;
		name.reset({ name: it.name });
		renaming = true;
	}

	/** What's left to sign in with, if it isn't much. */
	function without(it: Passkey): string[] {
		if (user.hasPassword || passkeys.data?.some((other) => other.works && other.id !== it.id)) return [];
		if (!user.ssoLinked) return ["It's the only way you have to sign in. Set a password or add another passkey first."];
		return it.works ? [`After that you can only sign in with ${sso}, and not while that's down.`] : [];
	}
	const remove = (it: Passkey) =>
		confirm({
			title: `Remove the passkey “${it.name}”?`,
			effects: [
				...without(it),
				'All your other browsers are signed out too, because whoever has a lost phone has what is signed in on it.',
				'Your phone or password manager may go on offering it until you delete it there.'
			],
			action: 'Remove passkey',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/me/passkeys/{id}', { params: { path: { id: it.id } } }));
				toast.ok('Passkey removed. Other browsers have to sign in again.');
				await Promise.all([passkeys.refresh(), refreshAll(), onchanged()]);
				if (!passkeys.error && signIn.data) await tellBrowser(signIn.data.passkeyAddress, user, passkeys.data ?? []);
			}
		});
	function askToRemove(it: Passkey) {
		const last = it.works && !passkeys.data?.some((other) => other.works && other.id !== it.id);
		if (last && session.me.signingInForce)
			return toast.error('Turn off “Ask for my passkey before I approve” first. This is your last passkey here.');
		return session.trusted ? remove(it) : session.signInFor(`#remove-${it.id}`);
	}

	// Back from signing in again for it. It's still a question, because anybody can make such a link.
	let arrived = false;
	$effect(() => {
		const list = passkeys.data;
		if (arrived || !list) return;
		arrived = true;
		untrack(() => {
			const it = list.find(({ id }) => page.url.hash === `#remove-${id}`);
			if (!it) return;
			void goto(resolve('me'), { replace: true, shallow: true }); // Once is enough, also after a reload.
			void remove(it);
		});
	});
</script>

<Loadable from={passkeys} rows={2}>
	{#snippet children(list)}
		{#if possible && !user.hasPassword && user.ssoLinked && !list.some((it) => it.works)}
			<Notice tone="warn" class="mb-4">If {sso} is down you can't sign in. Add a passkey now.</Notice>
		{/if}
		{#if list.length}
			<ul class="divide-y divide-line border-y border-line">
				{#each list as it (it.id)}
					<li class="flex flex-wrap items-center gap-x-5 gap-y-2 py-3.5">
						<KeyRound class="size-5 shrink-0 text-ink-2 max-sm:hidden" />
						<div class="min-w-0 flex-1 basis-56">
							<p class="font-semibold break-words">{it.name}</p>
							<p class="text-sm text-ink-2">
								{#if it.works}
									{it.synced ? 'Synced by your password manager' : 'Not synced'}, added <Time at={it.createdAt} />,
									{#if it.lastUsedAt}last used <Time at={it.lastUsedAt} />{:else}never used{/if}
								{:else}
									Made for <span class="break-all">{it.domain}</span>. Doesn't work here. Remove it and add a new one.
								{/if}
							</p>
						</div>
						<div class="flex gap-2">
							<Button size="small" look="quiet" class="max-sm:-ml-2.5" aria-label="Rename {it.name}" onclick={() => rename(it)}>
								Rename
							</Button>
							<Button size="small" aria-label="Remove {it.name}" onclick={() => askToRemove(it)}>Remove</Button>
						</div>
					</li>
				{/each}
			</ul>
		{/if}
		{#if signIn.data}
			<div class={list.length ? 'mt-4' : ''}>
				{#if possible}<Button onclick={add}>{list.length ? 'Add another passkey' : 'Add a passkey'}</Button>{/if}
				{#if failed}<Notice tone="bad" live class="mt-4">{failed}</Notice>{/if}
				<PasskeyPlace address={signIn.data.passkeyAddress} class="text-ink-2 {possible ? 'mt-3' : ''}" />
			</div>
		{/if}
		<Approving keys={list} onused={() => passkeys.refresh()} />
	{/snippet}
</Loadable>

<Dialog bind:open={renaming} title="Rename the passkey">
	<Form of={name} submit="Rename" ondone={() => (renaming = false)} oncancel={() => (renaming = false)}>
		<Field name="name" label="Name" help="Something you'll recognise when you've lost the device.">
			<Input autocomplete="off" bind:value={name.values.name} />
		</Field>
	</Form>
</Dialog>
