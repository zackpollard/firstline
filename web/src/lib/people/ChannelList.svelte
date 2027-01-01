<!-- The ways to reach one person: what they are, whether they work, and everything to do with them. -->
<script lang="ts">
	import Bell from '@lucide/svelte/icons/bell';
	import Mail from '@lucide/svelte/icons/mail';
	import MessageSquare from '@lucide/svelte/icons/message-square';
	import Moon from '@lucide/svelte/icons/moon';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Phone from '@lucide/svelte/icons/phone';
	import Plus from '@lucide/svelte/icons/plus';
	import Send from '@lucide/svelte/icons/send';
	import Smartphone from '@lucide/svelte/icons/smartphone';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import Webhook from '@lucide/svelte/icons/webhook';
	import { api, ApiError, call, type Channel } from '#lib/api/index.ts';
	import { byline, can, missing, nameOf, providerOf } from '#lib/config/catalog.ts';
	import { names, resource } from '#lib/data/index.ts';
	import { allVisible, visible } from '#lib/format.ts';
	import { Button, confirm, Empty, Glyph, Loadable, Managed, Menu, Notice, Switch, Time, toast } from '#lib/ui/index.ts';
	import ChannelDialog from './ChannelDialog.svelte';
	import { channelBody, reach } from './channels.ts';
	import LinkGroup from './LinkGroup.svelte';
	import NightDialog from './NightDialog.svelte';
	import PairApp from './PairApp.svelte';
	import { channelOf } from './this-device.ts';
	import ThisDevice from './ThisDevice.svelte';

	interface Props {
		userId: string;
		/** It's the signed-in person's own list, so this device can be added too. */
		self?: boolean;
		/** Told after a change, for pages that count channels. */
		onchanged?: () => void;
	}
	let { userId, self = false, onchanged }: Props = $props();

	const channels = resource(
		(signal) => call(api.GET('/api/v1/users/{id}/channels', { params: { path: { id: userId } }, signal })),
		{ on: ['settings.changed'] }
	);
	const kinds = resource(async (signal) => allVisible(await call(api.GET('/api/v1/channels/kinds', { signal }))));

	/** What a provider can ask for in its display data. */
	const icons: Record<string, typeof Bell> = {
		...{ bell: Bell, browser: Smartphone, mail: Mail, message: MessageSquare, phone: Phone, send: Send, webhook: Webhook }
	};
	const who = $derived(self ? 'you' : names.user(userId));

	let dialog = $state(false);
	let editing = $state.raw<Channel>();
	let linking = $state.raw<Channel>();
	let night = $state(false);
	/** The ID of the one it's about, because the channel itself changes meanwhile. */
	let forNight = $state<string>();
	/** The address of the browser someone is holding, as the server has it. */
	let here = $state<string>();
	function edit(channel: Channel | undefined) {
		editing = channel;
		dialog = true;
	}

	function ready(channel: Channel) {
		forNight = channel.id;
		night = true;
	}

	async function changed() {
		await channels.refresh();
		onchanged?.();
	}

	async function test(channel: Channel) {
		try {
			await call(api.POST('/api/v1/channels/{id}/test', { params: { path: { id: channel.id } } }));
			toast.ok(`Test sent through ${channel.name}, as loud as an urgent page. Check that it arrived.`);
		} catch (error) {
			if (!(error instanceof ApiError) || error.status !== 422) throw error;
			throw new ApiError(422, `The test through ${channel.name} failed. ${error.message}`);
		} finally {
			await changed();
		}
	}

	async function use(channel: Channel, enabled: boolean) {
		const body = { ...channelBody(channel), enabled };
		await call(api.PUT('/api/v1/channels/{id}', { params: { path: { id: channel.id } }, body }));
		toast.ok(enabled ? `Pages go through ${channel.name} again.` : `${channel.name} is off. No pages go through it.`);
		await changed();
	}

	const remove = (channel: Channel, last: boolean) =>
		confirm({
			title: `Delete the channel ${channel.name}?`,
			body: last
				? `It's the only one that's on, so no page would reach ${who} until there's another.`
				: 'Pages no longer go through it. To use it again, add it as a new channel.',
			action: 'Delete channel',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/channels/{id}', { params: { path: { id: channel.id } } }));
				toast.ok(`${channel.name} deleted.`);
				await changed();
			}
		});
</script>

{#snippet add()}
	<Button
		look={self && !channels.data?.length ? 'primary' : 'plain'}
		icon={Plus}
		size={self ? 'normal' : 'small'}
		disabled={!kinds.data}
		onclick={() => edit(undefined)}
	>
		Add a channel
	</Button>
{/snippet}

<Loadable from={channels} rows={2}>
	{#snippet children(list)}
		{const state = $derived(reach(list))}
		{#if self}
			<ThisDevice {userId} channels={list} bind:here {test} onadded={changed} onnight={ready} />
			<PairApp channels={list} onnight={ready} />
		{/if}
		{const mine = $derived(channelOf(list, here)?.id)}
		{#if state === 'failing' || state === 'urgent-only'}
			<Notice tone="warn" class="mt-4">
				{#if state === 'failing'}Every channel failed the last time, so a page may not reach {who}. Fix one and send a test.
				{:else}Only urgent pages reach {who}. One that can wait passes {self ? 'you' : 'them'} by.{/if}
			</Notice>
		{/if}
		{#if list.length}
			<ul class={['divide-y divide-line', self ? 'border-b border-line' : 'border-y border-line']}>
				{#each list as channel (channel.id)}
					{const provider = $derived(providerOf('channels', channel.kind))}
					{const Icon = $derived(icons[provider?.display.icon ?? 'bell'] ?? Bell)}
					{const kind = $derived(nameOf('channels', channel.kind))}
					{const gone = $derived(missing('channels', channel.kind))}
					{const by = $derived(byline(provider))}
					<li class="flex flex-wrap items-center gap-x-5 gap-y-3 py-3.5">
						<Icon class="size-5 shrink-0 text-ink-2 max-sm:hidden" />
						<div class={['min-w-0 flex-1 basis-64', !channel.enabled && 'text-ink-3']}>
							<p>
								<span class="font-semibold">{channel.name}</span>
								{#if channel.name !== kind && !can(provider, 'subscription')}<span class="text-ink-2">{kind}</span>{/if}
								{#if by}<span class="text-sm text-ink-2">{by}</span>{/if}
								{#if channel.device?.platform}<span class="text-ink-2">
										{channel.device.platform === 'ios' ? 'iPhone app' : 'Android app'}
										{visible(channel.device.version)}
									</span>{/if}
								{#if channel.id === mine}<span class="ml-1 rounded-sm bg-sunken px-1.5 py-0.5 text-sm">This device</span>{/if}
								{#if channel.urgentOnly}<span class="ml-1 rounded-sm bg-sunken px-1.5 py-0.5 text-sm">
										Urgent pages only
									</span>{/if}
								{#if channel.managed}<span class="ml-1.5"><Managed /></span>{/if}
							</p>
							<p class="text-sm text-ink-2">
								{#if gone}
									<span class="inline-flex items-baseline gap-1.5 font-medium text-bad-text">
										<Glyph shape="cross" class="translate-y-[0.1em] text-bad" />{gone} No page goes through it until Firstline has it.
									</span>
								{:else if channel.lastError}
									<span class="inline-flex items-baseline gap-1.5 font-medium text-bad-text">
										<Glyph shape="cross" class="translate-y-[0.1em] text-bad" />Last try failed: {visible(channel.lastError)}
									</span>
								{:else if channel.testedAt}
									<span class="inline-flex items-baseline gap-1.5">
										<Glyph shape="ok" class="translate-y-[0.1em] text-ok" /><span>Tested <Time at={channel.testedAt} /></span>
									</span>
								{:else}
									<span class="inline-flex items-baseline gap-1.5">
										<Glyph shape="unknown" class="translate-y-[0.1em] text-idle" />Never tested
									</span>
								{/if}{#if channel.device?.arrivedAt}
									&nbsp;· Last arrived <Time at={channel.device.arrivedAt} />
								{/if}{#if channel.summary && channel.summary.toLowerCase() !== channel.kind && channel.summary !== kind}
									&nbsp;· {visible(channel.summary)}
								{/if}
							</p>
							{#if channel.nightTestAt}
								<p class="text-sm text-ink-2">Night test at <Time at={channel.nightTestAt} as="clock" /></p>
							{/if}
							{#if channel.unlinked && !gone}
								<p class="mt-1 text-sm text-warn-text">Nobody is linked to this chat yet, so only Acknowledge works there.</p>
								{#if self}
									<Button size="small" class="mt-2" onclick={() => (linking = channel)}>Link my account</Button>
								{/if}
							{/if}
						</div>
						<div class="flex items-center gap-3">
							<Button size="small" onclick={() => test(channel)} blocked={gone ?? (!channel.enabled && 'It is off')}>
								Send a test
							</Button>
							{#if self && channel.id !== mine && channel.enabled && !gone}
								<Button size="small" icon={Moon} onclick={() => ready(channel)} aria-label="Night: will {channel.name} wake you?">
									Night
								</Button>
							{/if}
							{#if !channel.managed}
								{#if !gone}
									<Switch bare label="Use {channel.name}" checked={channel.enabled} onchange={(on) => use(channel, on)} />
								{/if}
								<Menu
									label="More for {channel.name}"
									items={[
										{ label: 'Edit', icon: Pencil, blocked: gone, run: () => edit(channel) },
										{
											label: 'Delete',
											icon: Trash2,
											danger: true,
											run: () => remove(channel, channel.enabled && list.filter((c) => c.enabled).length === 1)
										}
									]}
								/>
							{/if}
						</div>
					</li>
				{/each}
			</ul>
		{:else if self}
			<Empty title="Nothing can reach you yet">
				A page goes to every channel at once. Add at least one that makes a sound at night.
				{#snippet actions()}{@render add()}{/snippet}
			</Empty>
		{:else}
			<p class="border-t border-line pt-3 text-ink-2">No channels yet, so no page reaches {who}.</p>
		{/if}
		{#if list.length || !self}<div class="mt-4">{@render add()}</div>{/if}
		{#if self}<LinkGroup bind:channel={linking} onlinked={changed} />{/if}
		{const asleep = $derived(list.find((channel) => channel.id === forNight))}
		{#if asleep}<NightDialog bind:open={night} channel={asleep} here={asleep.id === mine} {test} onchanged={changed} />{/if}
		<ChannelDialog
			bind:open={dialog}
			kinds={kinds.data ?? []}
			{userId}
			{self}
			channel={editing}
			position={list.length}
			onsaved={async (saved) => {
				await changed();
				if (!editing)
					toast.ok(`${saved.name} added.`, { label: 'Send a test', run: () => void test(saved).catch(toast.error.bind(toast)) });
			}}
		/>
	{/snippet}
</Loadable>
