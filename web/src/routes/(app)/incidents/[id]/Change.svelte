<script lang="ts">
	import { resolve } from '$app/paths';
	import { onMount, tick } from 'svelte';
	import { api, call, ApiError, type RepositoryChange } from '#lib/api/index.ts';
	import { names, resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { missing } from '#lib/passkeys.ts';
	import PasskeyPlace from '#lib/parts/PasskeyPlace.svelte';
	import { ruleThatAllowed } from '#lib/people/suggestions.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Status, Notice, focusIfLost } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';
	import Diff from './Diff.svelte';

	let { change }: { change: RepositoryChange } = $props();
	const room = useRoom();
	const request = $derived(room.room.toolCalls.find((c) => c.id === change.id));
	/** A rule can stand in for the admin who'd have to approve it. */
	const rule = $derived(request && ruleThatAllowed(request));
	const undo = $derived.by(() => {
		const args = request?.args;
		return args && typeof args === 'object' && 'undo' in args && typeof args.undo === 'string' ? args.undo : undefined;
	});
	const original = $derived(room.room.changes?.find((c) => c.id === undo));
	// An undo can refer to a merged change in a different incident.
	const previous = resource(async (signal) => {
		if (!undo || original) return;
		const prior = await call(api.GET('/api/v1/toolcalls/{id}', { params: { path: { id: undo } }, signal }));
		const args = prior.args;
		if (prior.incidentId && args && typeof args === 'object' && 'title' in args && typeof args.title === 'string') {
			return { href: resolve(`incidents/${prior.incidentId}`) + '#change-' + prior.id, title: args.title };
		}
	});
	const source = $derived(original ? { title: original.title, href: '#change-' + original.id } : previous.data);
	let article = $state<HTMLElement>();
	// The router can reach the fragment before the room has loaded.
	onMount(() => {
		if (location.hash === '#change-' + change.id) article?.scrollIntoView({ block: 'start' });
	});
	const admin = $derived(session.can('admin'));
	const waiting = $derived(
		change.state === 'waiting' && !change.approvedBy && request?.status === 'pending_approval' && !room.resolved
	);
	/** Where they can approve, if their passkey doesn't work at this address. */
	const elsewhere = $derived(
		session.me.signingInForce && missing(session.me.passkeyAddress ?? '') === 'address'
			? `${session.me.passkeyAddress}${resolve(`incidents/${room.id}`)}#change-${change.id}`
			: undefined
	);
	let progress = $state('');
	let conflict = $state('');
	let status = $state<HTMLElement>();
	async function decide(approve: boolean) {
		if (progress || !waiting || !admin || (approve && !change.diff)) return;
		progress = approve ? 'Sending approval…' : 'Declining the change…';
		conflict = '';
		await tick();
		focusIfLost(() => status);
		try {
			await call(api.POST('/api/v1/toolcalls/{id}/decide', { params: { path: { id: change.id } }, body: { approve } }));
			progress = approve ? 'Approved. Waiting for Firstline to check the files.' : 'Declined. This change won’t run.';
		} catch (error) {
			if (!(error instanceof ApiError) || error.status !== 409) {
				progress = '';
				throw error;
			}
			progress = 'Checking the latest decision…';
			conflict = error.message;
		}
		await room.refresh();
		if (conflict) progress = '';
		await tick();
		if (document.activeElement === status) status?.scrollIntoView({ block: 'nearest' });
	}
</script>

<article
	bind:this={article}
	id={'change-' + change.id}
	aria-labelledby={'title-' + change.id}
	class={['mt-6 scroll-mt-24 space-y-3 border-t-4 pt-3 wrap-anywhere', waiting && admin ? 'border-call' : 'border-line-strong']}
>
	<div>
		<p class="text-sm font-medium text-ink-2">The responder’s proposal for <code>{visible(change.repository)}</code></p>
		<h2 id={'title-' + change.id} class="mt-1 text-2xl">{visible(change.title)}</h2>
		{#if undo}<p>
				Undoes: {#if source}<a class="link" href={source.href}>{visible(source.title)}</a>{:else}{visible(undo)}{/if}
			</p>{/if}
		<p class="mt-2 border-l-3 border-line-strong pl-3 whitespace-pre-line">{visible(change.reason)}</p>
	</div>
	{#if waiting && admin}
		{#if change.diff}<Diff patch={change.diff} />{:else}<p role="alert">
				The diff is missing. Reload to review it before approving.
			</p>{/if}
		<p>
			Starts the repository’s workflow, which checks exactly this change and merges it if it passes. Deploying it is up to the
			repository. If Firstline can’t tell how it ended, it asks you to look at the run.
		</p>
	{/if}
	{#snippet checks()}<p><strong>How the responder will check</strong><br />{visible(change.checks)}</p>{/snippet}
	{#if waiting}
		{@render checks()}
		{#if change.warning}<Notice tone="warn">{visible(change.warning)}</Notice>{/if}
	{/if}
	<div role="status" tabindex="-1" bind:this={status} class="scroll-mt-24 scroll-mb-40 outline-none">
		{#if waiting}
			{#if progress}{progress}{:else if !admin}An admin can review and approve this change.{/if}
		{:else}
			<Status group="changeState" value={change.state} />
			<p>{visible(change.sentence)}</p>
			{#if change.approvedBy}<p class="mt-1 text-sm text-ink-2">Approved by {names.user(change.approvedBy)}</p>
			{:else if rule}<p class="mt-1 text-sm text-ink-2">Allowed by the rule “{visible(rule)}”</p>{/if}
			<div class="flex gap-4">
				{#if change.pullUrl}<a class="link" href={change.pullUrl}>Pull request</a>{/if}
				{#if change.runUrl}<a class="link" href={change.runUrl}>Workflow run</a>{/if}
			</div>
		{/if}
	</div>
	{#if conflict}<Notice tone="warn" live title="Your answer wasn't taken">{visible(conflict)}</Notice>{/if}
	{#if waiting && admin && !progress}
		<div class="flex flex-wrap gap-2 [&_button]:min-h-11 [&_button]:scroll-mb-40">
			<Button look="call" disabled={!change.diff} {...elsewhere ? { href: elsewhere } : { onclick: () => decide(true) }}>
				Approve and apply
			</Button>
			<Button onclick={() => decide(false)}>Don't apply</Button>
		</div>
		{#if session.me.signingInForce}
			<PasskeyPlace address={session.me.passkeyAddress ?? ''} class="text-sm text-ink-2" />
		{/if}
	{:else if !waiting}
		{#if !['refused', 'failed', 'withdrawn'].includes(change.state)}{@render checks()}{/if}
		{#if admin && change.diff}<details>
				<summary class="cursor-pointer py-2 font-medium">Review the diff</summary><Diff patch={change.diff} />
			</details>{/if}
	{/if}
</article>
