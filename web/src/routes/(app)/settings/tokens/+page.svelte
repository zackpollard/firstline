<script lang="ts">
	import Ban from '@lucide/svelte/icons/ban';
	import Plus from '@lucide/svelte/icons/plus';
	import { api, call, type ApiToken } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { resource } from '#lib/data/index.ts';
	import {
		Button,
		confirm,
		Dialog,
		Empty,
		Glyph,
		Loadable,
		Menu,
		PageTitle,
		Person,
		Section,
		Table,
		Time,
		toast
	} from '#lib/ui/index.ts';
	import { labels } from '#lib/words.ts';
	import TokenForm from './TokenForm.svelte';

	const tokens = resource((signal) => call(api.GET('/api/v1/tokens', { signal })), { on: ['settings.changed'] });
	let dialog = $state(false);
	const expired = (t: ApiToken) => !!t.expiresAt && Date.parse(t.expiresAt) < slowClock.now;

	const revoke = (token: ApiToken) =>
		confirm({
			title: `Revoke the token ${token.name}?`,
			body: 'Whatever uses it is refused from now on. To let it back in, create a new token.',
			action: 'Revoke token',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/tokens/{id}', { params: { path: { id: token.id } } }));
				toast.ok(`${token.name} revoked.`);
				await tokens.refresh();
			}
		});
</script>

{#snippet name(t: ApiToken)}
	<div>
		<span class="font-semibold">{t.name}</span>
		<span class="block text-sm font-normal text-ink-2">ends in <span class="font-mono">{t.hint}</span></span>
		{#if t.blocked}
			<p class="mt-1 flex max-w-xs gap-1.5 text-sm font-medium whitespace-normal text-bad-text">
				<Glyph shape="stop" class="mt-[0.2em] text-bad" /><span>Refused. {t.blocked}</span>
			</p>
		{/if}
	</div>
{/snippet}
{#snippet scope(t: ApiToken)}{labels.tokenScope[t.scope]}{/snippet}
{#snippet used(t: ApiToken)}{#if t.lastUsedAt}<Time at={t.lastUsedAt} />{:else}<span class="text-ink-2">
			Never
		</span>{/if}{/snippet}
{#snippet expires(t: ApiToken)}
	{#if !t.expiresAt}Never{:else if expired(t)}Expired <Time at={t.expiresAt} />{:else}<Time at={t.expiresAt} />{/if}
{/snippet}
{#snippet by(t: ApiToken)}{#if t.createdBy}<Person id={t.createdBy} />{:else}<span class="text-ink-2">
			Someone who left
		</span>{/if}{/snippet}
{#snippet more(t: ApiToken)}
	<Menu label="More for {t.name}" items={[{ label: 'Revoke', icon: Ban, danger: true, run: () => revoke(t) }]} />
{/snippet}
{#snippet add()}<Button look="primary" icon={Plus} onclick={() => void (dialog = true)}>Create a token</Button>{/snippet}

<PageTitle title="API tokens · Settings" />
<Section
	title="API tokens"
	help="Keys for scripts and agents outside Firstline. Each may do one kind of thing, for as long as whoever made it is an admin."
>
	{#snippet actions()}{#if tokens.data?.length}{@render add()}{/if}{/snippet}
	<Loadable from={tokens}>
		{#snippet children(list)}
			{#if list.length}
				<Table
					label="API tokens"
					rows={list}
					key={(t) => t.id}
					dimmed={expired}
					actions={more}
					columns={[
						{ label: 'Name', cell: name, sort: (t) => t.name },
						{ label: 'May', cell: scope, sort: (t) => t.scope },
						{ label: 'Last used', cell: used, sort: (t) => t.lastUsedAt ?? '' },
						{ label: 'Expires', cell: expires, sort: (t) => t.expiresAt ?? '9' },
						{ label: 'Created by', cell: by }
					]}
				/>
			{:else}
				<Empty title="No tokens">
					Create one so your build server can tell Firstline what was deployed. Then the responder knows what changed before
					something broke.
					{#snippet actions()}{@render add()}{/snippet}
				</Empty>
			{/if}
		{/snippet}
	</Loadable>
</Section>

<Dialog bind:open={dialog} title="Create a token">
	<TokenForm onsaved={() => tokens.refresh()} onclose={() => (dialog = false)} />
</Dialog>
