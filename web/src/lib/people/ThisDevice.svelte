<!-- Sets up the browser someone is holding to receive pages, and says what's in the way when it can't. -->
<script lang="ts">
	import BellRing from '@lucide/svelte/icons/bell-ring';
	import Moon from '@lucide/svelte/icons/moon';
	import { onMount } from 'svelte';
	import { api, ApiError, call, type Channel } from '#lib/api/index.ts';
	import { pushSupport, subscribeToPush } from '#lib/push.ts';
	import { Button, Glyph } from '#lib/ui/index.ts';
	import { deviceName, handheld } from './devices.ts';
	import { channelOf, endpointHash, thisDevice } from './this-device.ts';

	interface Props {
		userId: string;
		channels: readonly Channel[];
		/** This browser's address as the server has it, once it's known. */
		here?: string | undefined;
		/** Sends a test through a channel, and says how it went. */
		test: (channel: Channel) => Promise<void>;
		onadded: () => Promise<unknown>;
		/** Opens what makes this device loud enough for the night. */
		onnight: (channel: Channel) => void;
	}
	let { userId, channels, here = $bindable(), test, onadded, onnight }: Props = $props();

	const support = pushSupport();
	const name = deviceName(navigator.userAgent);
	let refused = $state(false);

	onMount(async () => {
		// Without it the button to set this browser up is still right: it finds the subscription that's there.
		if (support === 'ready') here = await thisDevice().catch(() => undefined);
	});
	const known = $derived(channelOf(channels, here));

	const advice = {
		blocked:
			'Notifications from Firstline are blocked in this browser. Allow them in its settings for this site, then load the page again.',
		'install-first':
			'On an iPhone or iPad, add Firstline to your home screen first: Share, then Add to Home Screen. Open it from there and come back here.',
		'needs-https': 'Browsers only allow this over HTTPS. Open Firstline at its https:// address.',
		unsupported: "This browser can't receive notifications. Try another one, or add a channel below."
	};

	async function enrol() {
		refused = false;
		const { key } = await call(api.GET('/api/v1/channels/webpush-key'));
		let subscription: PushSubscriptionJSON | undefined;
		try {
			subscription = await subscribeToPush(key);
		} catch (error) {
			throw new ApiError(
				0,
				"This browser couldn't reach its push service, so nothing was set up. Try again, or use another channel.",
				{},
				{ cause: error }
			);
		}
		if (!subscription) {
			refused = true;
			return;
		}
		const body = { kind: 'webpush' as const, name, config: subscription, position: channels.length };
		const made = await call(api.POST('/api/v1/users/{id}/channels', { params: { path: { id: userId } }, body }));
		here = subscription.endpoint && (await endpointHash(subscription.endpoint));
		await onadded();
		await test(made);
		// The test is there now, and it's what the settings can be reached from.
		if (handheld(navigator.userAgent)) onnight(made);
	}
</script>

<div class="flex flex-wrap items-center gap-x-5 gap-y-3 border-y border-line py-4">
	<BellRing class="size-5 shrink-0 text-ink-2 max-sm:hidden" />
	<div class="min-w-0 flex-1 basis-64">
		{#if known?.enabled}
			<p class="flex items-center gap-2 font-semibold">
				<Glyph shape="ok" class="text-ok" />This device gets your {known.urgentOnly ? 'urgent ' : ''}pages
			</p>
			<p class="text-ink-2">It's in the list as {known.name}.</p>
		{:else if known}
			<p class="flex items-center gap-2 font-semibold"><Glyph shape="hold" class="text-idle" />This device is switched off</p>
			<p class="text-ink-2">It's in the list as {known.name}. Switch it on there to get pages here again.</p>
		{:else if support === 'ready'}
			<p class="font-semibold">Get pages on this device</p>
			<p class="text-ink-2">
				{#if refused}The browser said no, so nothing was set up. Press the button again and allow notifications.
				{:else}Your browser asks for permission, then Firstline sends a test to {name}.{/if}
			</p>
		{:else}
			<p class="font-semibold">This device can't get pages yet</p>
			<p class="max-w-prose text-ink-2">{advice[support]}</p>
		{/if}
	</div>
	{#if support === 'ready' && !known}<Button look="primary" onclick={enrol}>Set up this device</Button>{/if}
	{#if known?.enabled}<Button icon={Moon} onclick={() => onnight(known)}>Will it wake you?</Button>{/if}
</div>
