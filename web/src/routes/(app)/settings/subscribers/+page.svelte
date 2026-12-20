<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { resolve } from '$app/paths';
	import { api, call, type Subscription } from '#lib/api/index.ts';
	import { names, resource, shared } from '#lib/data/index.ts';
	import { listed } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		confirm,
		Dialog,
		Empty,
		Glyph,
		Loadable,
		Menu,
		PageTitle,
		SearchInput,
		Section,
		Table,
		Time,
		toast
	} from '#lib/ui/index.ts';
	import WebhookForm from './WebhookForm.svelte';

	const subscriptions = resource((signal) => call(api.GET('/api/v1/subscriptions', { signal })), { on: ['settings.changed'] });
	let dialog = $state(false);
	let search = $state('');

	const remove = (it: Subscription) =>
		confirm({
			title: it.kind === 'email' ? `Remove the subscriber ${it.target}?` : `Remove the webhook to ${it.target}?`,
			body:
				it.kind === 'email'
					? "They get no more email and aren't told. They can subscribe again on the status page."
					: 'Nothing is sent there any more. Adding it again makes a new signing key.',
			action: it.kind === 'email' ? 'Remove subscriber' : 'Remove webhook',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/subscriptions/{id}', { params: { path: { id: it.id } } }));
				toast.ok(it.kind === 'email' ? 'Subscriber removed.' : 'Webhook removed.');
				await subscriptions.refresh();
			}
		});
</script>

{#snippet target(s: Subscription)}<span class="break-all">{s.target}</span>{/snippet}
{#snippet address(s: Subscription)}<span class="font-mono text-[0.95em] break-all">{s.target}</span>{/snippet}
{#snippet about(s: Subscription)}{s.components.length ? listed(s.components.map(names.component)) : 'Everything'}{/snippet}
{#snippet wants(s: Subscription)}
	{#if !s.confirmedAt}<span class="text-ink-2">Asked for:{' '}</span>{/if}{@render about(s)}
{/snippet}
{#snippet reach(s: Subscription)}{s.internal ? 'Also what is internal' : 'Only what is public'}{/snippet}
{#snippet since(s: Subscription)}
	{#if s.confirmedAt}<Time at={s.confirmedAt} />
	{:else}<span class="inline-flex items-center gap-1.5">
			<Glyph shape="step0" class="text-idle" />Hasn't confirmed yet, so gets nothing
		</span>{/if}
{/snippet}
{#snippet more(s: Subscription)}
	<Menu label="More for {s.target}" items={[{ label: 'Remove', icon: Trash2, danger: true, run: () => remove(s) }]} />
{/snippet}
{#snippet add()}<Button look="primary" icon={Plus} onclick={() => void (dialog = true)}>Add a webhook</Button>{/snippet}

<PageTitle title="Subscribers · Settings" />
<Loadable from={subscriptions}>
	{#snippet children(all)}
		{const people = $derived(all.filter((s) => s.kind === 'email'))}
		{const hooks = $derived(all.filter((s) => s.kind === 'webhook'))}
		{const found = $derived(people.filter((s) => s.target.toLowerCase().includes(search.trim().toLowerCase())))}
		<div class="space-y-10">
			<Section
				title="Webhooks"
				count={hooks.length || undefined}
				help="Send news about incidents and maintenance to a chat room or your own program."
			>
				{#snippet actions()}{#if hooks.length}{@render add()}{/if}{/snippet}
				{#if hooks.length}
					<Table
						label="Webhooks"
						rows={hooks}
						key={(s) => s.id}
						actions={more}
						columns={[
							{ label: 'Address', cell: address },
							{ label: 'About', cell: about },
							{ label: 'Gets', cell: reach },
							{ label: 'Since', cell: since }
						]}
					/>
				{:else}
					<Empty title="No webhooks">
						Add one to post incidents to a chat room, or to start something of your own when they change.
						{#snippet actions()}{@render add()}{/snippet}
					</Empty>
				{/if}
			</Section>

			<Section
				title="Email subscribers"
				count={people.filter((s) => s.confirmedAt).length || undefined}
				help="People who asked on the status page to hear about public incidents and maintenance. Someone who asks for other components later keeps what's listed here until they confirm that by email too."
			>
				{#snippet actions()}
					{#if people.length > 10}<SearchInput bind:value={search} label="Find an address" pause={0} class="w-56" />{/if}
				{/snippet}
				{#if found.length}
					<Table
						label="Email subscribers"
						rows={found}
						key={(s) => s.id}
						actions={more}
						columns={[
							{ label: 'Address', cell: target, sort: (s) => s.target },
							{ label: 'About', cell: wants },
							{ label: 'Since', cell: since, sort: (s) => s.confirmedAt ?? '' }
						]}
					/>
				{:else if people.length}
					<Empty title="No such address">Nobody with “{search}” in their address has subscribed.</Empty>
				{:else if shared.settings.data?.statusPage.subscriptions === false}
					<Empty title="Subscribing is switched off">
						Visitors can't subscribe now. <a class="link" href={resolve('settings')}> Allow it in the status page settings </a>.
					</Empty>
				{:else}
					<Empty title="Nobody has subscribed yet">
						Visitors do it themselves on <a class="link" href={session.me.statusUrl} target="_blank" rel="noopener noreferrer">
							the status page
						</a>, and confirm by email.
					</Empty>
				{/if}
			</Section>
		</div>
	{/snippet}
</Loadable>

<Dialog bind:open={dialog} title="Add a webhook">
	<WebhookForm onsaved={() => subscriptions.refresh()} onclose={() => (dialog = false)} />
</Dialog>
