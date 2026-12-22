<!--
  Adds a way to reach someone, or changes one. The fields come from the server's description of the
  kind, so a kind it learns later needs nothing here. This browser's own notifications aren't in the
  list; `ThisDevice` sets those up.
-->
<script lang="ts">
	import ChatLink from './ChatLink.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import { api, call, type Channel, type ChannelKindInfo } from '#lib/api/index.ts';
	import { can, nameOf, providerOf } from '#lib/config/catalog.ts';
	import ProviderFields from '#lib/config/ProviderFields.svelte';
	import { names } from '#lib/data/index.ts';
	import { Button, Checkbox, Dialog, Field, Form, form, Input, toast } from '#lib/ui/index.ts';
	import { channelConfig, startValues } from './channels.ts';

	interface Props {
		open: boolean;
		kinds: readonly ChannelKindInfo[];
		userId: string;
		/** The channel to change. Without one it's a new one. */
		channel?: Channel | undefined;
		/** Where a new one goes in the list. */
		position?: number;
		self: boolean;
		onsaved: (channel: Channel) => Promise<unknown>;
	}
	let { open = $bindable(), kinds, userId, channel, position = 0, self, onsaved }: Props = $props();

	let chosen = $state<ChannelKindInfo>();
	let replacing = $state(false);
	let proof = $state<{ token: string; code: string }>();
	const kind = $derived(channel ? kinds.find((k) => k.kind === channel.kind) : chosen);
	const label = (k: string) => nameOf('channels', k);
	/** It's one browser's address, which only that browser can give. */
	const enrolled = (k: ChannelKindInfo) => can(providerOf('channels', k.kind), 'subscription');
	const chat = $derived(kind && providerOf('channels', kind.kind)?.display.chat);
	const settings = $derived(!channel || replacing);

	/** The switches that were changed here. The others may have been changed elsewhere since, so they aren't sent. */
	function switched(config: Record<string, string>) {
		const changed = Object.entries(channel?.chatOptions ?? {}).filter(([key, was]) => config[key] !== was);
		return changed.length ? { config: Object.fromEntries(changed.map(([key]) => [key, config[key]!])) } : {};
	}

	const draft = form({ name: '', urgentOnly: false, config: {} as Record<string, string> }, async (values) => {
		const body = {
			...(settings && chat && proof && proof.token === values.config[chat.token] && { linkCode: proof.code }),
			...{ name: values.name, urgentOnly: values.urgentOnly, position: channel?.position ?? position },
			...{ kind: kind!.kind as Channel['kind'], enabled: channel?.enabled ?? true },
			...(settings ? { config: channelConfig(kind!, values.config) } : switched(values.config))
		};
		const saved = channel
			? await call(api.PUT('/api/v1/channels/{id}', { params: { path: { id: channel.id } }, body }))
			: await call(api.POST('/api/v1/users/{id}/channels', { params: { path: { id: userId } }, body }));
		await onsaved(saved);
		if (channel) toast.ok(`${saved.name} saved.`);
	});

	function choose(next: ChannelKindInfo | undefined) {
		chosen = next;
		if (next) draft.reset({ name: label(next.kind), urgentOnly: false, config: startValues(next) });
	}

	/** Asks for the address and keys again. They may be another chat's, which nobody has let approve yet. */
	function replace() {
		replacing = true;
		if (chat) draft.values.config[chat.approval] = 'false';
	}

	$effect(() => {
		if (!open) return;
		replacing = false;
		proof = undefined;
		if (channel) {
			const known = kinds.find((k) => k.kind === channel.kind);
			draft.reset({
				name: channel.name,
				urgentOnly: channel.urgentOnly,
				config: known ? { ...startValues(known), ...channel.chatOptions } : {}
			});
		} else choose(undefined);
	});

	const title = $derived(channel ? `Edit ${channel.name}` : kind ? `New channel: ${label(kind.kind)}` : 'Add a channel');
	const whom = $derived(self ? 'you' : names.user(userId));
</script>

<Dialog bind:open {title} {...!kind && !channel && { description: `How should Firstline reach ${whom}?` }}>
	{#if !kind}
		<ul class="-my-2 divide-y divide-line">
			{#each kinds.filter((k) => !enrolled(k)) as option (option.kind)}
				<li>
					<button
						type="button"
						disabled={!option.available}
						onclick={() => choose(option)}
						class="-mx-2 flex w-[calc(100%+1rem)] items-center gap-3 rounded-md px-2 py-3 text-left not-disabled:hover:bg-hover disabled:cursor-not-allowed"
					>
						<span class="min-w-0 flex-1">
							<span class={['block font-semibold', !option.available && 'text-ink-3']}>{label(option.kind)}</span>
							<span class="block text-sm text-ink-2">
								{option.description}
								{#if !option.available}<span class="mt-0.5 block text-warn-text">Not available. {option.unavailable}</span>{/if}
							</span>
						</span>
						{#if option.available}<ChevronRight class="size-4 shrink-0 text-ink-2" />{/if}
					</button>
				</li>
			{/each}
		</ul>
	{:else}
		<Form
			of={draft}
			submit={channel ? 'Save channel' : 'Add channel'}
			ondone={() => (open = false)}
			oncancel={() => (open = false)}
		>
			<p class="-mb-1 text-ink-2">
				{kind.description}
				{kind.canAck ? 'Acknowledge a page from the message itself.' : 'The message links to a page where you can acknowledge.'}
			</p>
			<Field name="name" label="Name" help="Tells your channels apart, such as Work phone.">
				<Input bind:value={draft.values.name} />
			</Field>
			{#if settings || (chat && self && channel?.chatOptions)}
				{#each kind.fields.filter((f) => settings || f.type === 'boolean') as field (field.name)}
					{#if chat && self && field.name === chat.address}
						<ChatLink
							kind={kind.kind}
							token={draft.values.config[chat.token] ?? ''}
							help={chat.help}
							onlink={(account, code) => {
								if (chat) proof = { token: draft.values.config[chat.token] ?? '', code };
								if (chat) draft.values.config[chat.address] = account;
							}}
						/>
					{/if}
					{#if field.name === chat?.approval && !self}
						<p class="text-sm text-ink-2">Only the owner can enable approvals.</p>
					{:else}
						<ProviderFields fields={[field]} bind:values={draft.values.config} />
					{/if}
				{/each}
			{/if}
			{#if !settings && kind.fields.length && !enrolled(kind)}
				<div class="border-y border-line py-3">
					<p>Its address and keys are stored and stay as they are. Firstline doesn't show them again.</p>
					<div class="mt-2.5"><Button size="small" onclick={replace}>Enter new ones</Button></div>
				</div>
			{/if}
			<Checkbox
				bind:checked={draft.values.urgentOnly}
				label="Only for urgent pages"
				help="Stays quiet for pages that can wait. Good for a phone call."
			/>
			{#snippet actions()}
				{#if !channel}<Button look="quiet" onclick={() => choose(undefined)}>Choose another kind</Button>{/if}
			{/snippet}
		</Form>
	{/if}
</Dialog>
