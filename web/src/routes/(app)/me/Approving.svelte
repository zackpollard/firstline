<!-- Whether somebody confirms with their passkey what they approve, and what follows from turning that on. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { refreshAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api, ApiError, call, type Channel, type Passkey } from '#lib/api/index.ts';
	import { providerOf } from '#lib/config/catalog.ts';
	import { resource } from '#lib/data/index.ts';
	import { handheld } from '#lib/people/devices.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Dialog, Glyph, Notice, toast } from '#lib/ui/index.ts';

	let { keys, onused }: { keys: readonly Passkey[]; onused: () => Promise<unknown> } = $props();

	// It can be turned on or off on another device while this page is open, and mustn't say otherwise then.
	resource(() => untrack(() => session.load(fetch)), { on: ['settings.changed'] });

	const on = $derived(session.me.signsApprovals);
	const inForce = $derived(session.me.signingInForce);
	const here = $derived(keys.filter((it) => it.works));
	const onPhone = $derived(here.some((it) => it.phoneUsedAt));
	/** It would be gone with its device. */
	const alone = $derived(here.length === 1 && !here[0]!.synced ? here[0] : undefined);

	const channels = resource(
		(signal) => call(api.GET('/api/v1/users/{id}/channels', { params: { path: { id: session.user.id } }, signal })),
		{ on: ['settings.changed'] }
	);
	const approval = ({ kind }: Channel) => providerOf('channels', kind)?.display.chat?.approval;
	const chats = $derived(channels.data?.filter((it) => it.enabled && approval(it)) ?? []);
	const losing = $derived(chats.filter((it) => it.chatOptions?.[approval(it)!] === 'true'));

	/** Turning it on asks for the passkey here, so on a phone only the way from a chat is left to try. */
	const phone = handheld(navigator.userAgent);

	let asking = $state(false);
	const profile = $derived(`${session.me.passkeyAddress}${resolve('me')}#passkeys`);
	const code = async (link: string) => (await import('qrcode')).toDataURL(link, { width: 160, margin: 4 });

	async function set(to: boolean) {
		// Without a passkey that works here, only a recent sign-in can turn it off.
		if (!to && !inForce && !session.fresh) return session.signInFor('#passkeys');
		try {
			await call(api.PUT('/api/v1/me/passkeys/approvals', { body: { on: to } }));
		} catch (error) {
			if (error instanceof ApiError && error.signInAgain) return session.signInFor('#passkeys');
			throw error;
		}
		await Promise.all([refreshAll(), onused()]);
		asking = false;
		toast.ok(to ? 'Firstline asks for your passkey before you approve.' : "Firstline doesn't ask for your passkey any more.");
	}
	async function attempt() {
		await call(api.POST('/api/v1/me/passkeys/try'));
		await onused();
		toast.ok('Your passkey works here.');
	}
	async function send({ id, name }: Channel) {
		await call(api.POST('/api/v1/channels/{id}/passkey-link', { params: { path: { id } } }));
		toast.ok(`Link sent through ${name}. Open it on your phone.`);
	}
</script>

{#if on || here.length}
	<div class="mt-6 flex flex-wrap items-center justify-between gap-x-6 gap-y-3 border-y border-line py-4">
		<div class="min-w-0 flex-1 basis-72">
			<h3 class="font-sans! text-base font-semibold!">Ask for my passkey before I approve</h3>
			<p class="text-ink-2">Also asks when you run something yourself or change who and what may act.</p>
			{#if on}
				<p class="mt-1.5 flex items-baseline gap-1.5">
					{#if !inForce}
						<Glyph shape="warn" class="text-warn" />
						<span>
							Off, because your passkeys belong to <span class="break-all">{keys[0]?.domain ?? 'another address'}</span>.
						</span>
					{:else if onPhone}
						<Glyph shape="ok" class="text-ok" />On
					{:else}
						<Glyph shape="warn" class="text-warn" />On. Not tried on a phone yet.
					{/if}
				</p>
			{/if}
		</div>
		<div class="flex flex-wrap gap-2">
			{#if here.length}<Button onclick={attempt}>Try my passkey</Button>{/if}
			{#if on}<Button onclick={() => set(false)}>Turn off</Button>
			{:else}<Button onclick={() => (asking = true)}>Turn on</Button>{/if}
		</div>
	</div>
{/if}

<Dialog
	bind:open={asking}
	title="Ask for your passkey before you approve?"
	description="Each time it takes your face, your fingerprint or your PIN. A browser or chat that you left open isn't enough to approve as you then."
>
	<div class="space-y-4">
		{#if losing.length}
			<Notice tone="warn">
				Approve disappears from your chats: {losing.map((it) => it.name).join(', ')}. You can still deny there.
			</Notice>
		{/if}
		{#if alone}
			<Notice tone="warn">“{alone.name}” isn't synced. If you lose it, an admin has to help you. Add a second one.</Notice>
		{/if}
		{#if onPhone}
			<p class="flex items-baseline gap-1.5"><Glyph shape="ok" class="text-ok" />Your passkey works on your phone.</p>
		{:else if !phone || chats.length}
			<Notice tone="warn" title="Pages reach you on your phone. Try your passkey {phone ? 'the same way' : 'there'} first.">
				<div class="mt-2 flex flex-wrap items-center gap-x-4 gap-y-3">
					{#if !phone}
						{#await code(profile) then image}
							<img width="144" height="144" src={image} alt="Scan to open your profile on your phone" />
						{/await}
					{/if}
					<div class="min-w-0 flex-1 basis-48 space-y-3">
						<p>
							{phone ? 'Open the link in your chat' : 'Open your profile there'} and press “Try my passkey”.
							{#if chats.length}A chat may open links in a browser that has no passkeys.{/if}
						</p>
						{#each chats as chat (chat.id)}
							<Button size="small" onclick={() => send(chat)}>Send the link to {chat.name}</Button>
						{/each}
					</div>
				</div>
			</Notice>
		{/if}
		<div class="flex flex-col gap-2.5 pt-2 md:flex-row-reverse">
			<Button look="primary" onclick={() => set(true)}>
				{onPhone || (phone && !chats.length) ? 'Turn on' : 'Turn on anyway'}
			</Button>
			<Button onclick={() => (asking = false)}>Cancel</Button>
		</div>
	</div>
</Dialog>
