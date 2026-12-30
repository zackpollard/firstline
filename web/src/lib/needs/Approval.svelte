<!--
  One action that waits for a yes or a no. What would run is Firstline's own rendering of the stored call;
  what the caller says about it is kept apart and marked as its claim. Used by the "needs you" sheet and
  the incident room.
-->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { tick } from 'svelte';
	import { api, ApiError, call as request, signing, Unsigned, type ToolCall } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import { missing } from '#lib/passkeys.ts';
	import CallStatus from '#lib/parts/CallStatus.svelte';
	import NoPasskey from '#lib/parts/NoPasskey.svelte';
	import PasskeyPlace from '#lib/parts/PasskeyPlace.svelte';
	import { Button, Checkbox, Field, Notice, Textarea, Time, toast } from '#lib/ui/index.ts';
	import { needsAdmin } from './needs.svelte.ts';
	import RequestedAction from './RequestedAction.svelte';

	interface Props {
		call: ToolCall;
		ondecided?: () => void;
		/** Offers to approve similar calls too, and opens whatever lets someone say which. Replaces the checkbox. */
		onsimilar?: () => void;
	}
	let { call, ondecided, onsimilar }: Props = $props();

	let again = $state(false);
	/** An answer is on its way. What it says can't be changed then, or they'd sign something else than what they see. */
	let deciding = $state(false);
	let rejecting = $state(false);
	let comment = $state('');
	/** Why the server didn't take the answer, and how the call is now if that could be found out. */
	let refused = $state.raw<{ why: string; now: ToolCall | undefined }>();
	/** Their passkey didn't agree to it. */
	let unsigned = $state.raw<Unsigned>();
	/** What would run. The server knows first when it changed, and then this has to be read again. */
	let action = $derived(call.approvalAction);
	/** Where they can approve, if their passkey doesn't work at this address. */
	const elsewhere = $derived(
		session.me.signingInForce && missing(session.me.passkeyAddress ?? '') === 'address'
			? `${session.me.passkeyAddress}${resolve(`incidents/${call.incidentId}`)}#needs`
			: undefined
	);
	/** The call went on without this answer, while it's still on the list here. */
	const over = $derived(refused?.now && refused.now.status !== 'pending_approval' ? refused.now : undefined);
	const blocked = $derived(over && 'It no longer waits for an answer');

	let article = $state<HTMLElement>();
	/** The button that was pressed to go back is gone, so the focus goes to the one that started it. */
	async function back() {
		rejecting = false;
		await tick();
		article?.querySelector<HTMLElement>('[data-reject]')?.focus();
	}

	async function decide(approve: boolean) {
		deciding = true;
		try {
			await answer(approve);
		} finally {
			deciding = false;
		}
	}

	async function answer(approve: boolean) {
		refused = unsigned = undefined;
		try {
			await request(
				api.POST('/api/v1/toolcalls/{id}/decide', {
					params: { path: { id: call.id } },
					// A grant without patterns allows exactly this call again.
					body: { approve, ...(comment && { comment }), ...(approve && again && { grant: {} }) },
					fetch: signing(action)
				})
			);
		} catch (error) {
			if (error instanceof Unsigned) {
				unsigned = error;
				if (error.now) action = error.now;
				return;
			}
			if (!(error instanceof ApiError) || error.status !== 409) throw error;
			// Someone else decided, or something changed since it was asked for. Usually it's gone from the list then.
			// If it isn't, that says nothing about the call: the list may not have loaded. Only the call itself does.
			ondecided?.();
			const current = request(api.GET('/api/v1/toolcalls/{id}', { params: { path: { id: call.id } } }));
			const [now] = await Promise.all([current.catch(() => undefined), shared.waiting.refresh()]);
			await tick();
			if (article?.isConnected) refused = { why: error.message, now };
			else toast.error(error);
			return;
		}
		// It's only put down as approved here. Firstline checks once more before it starts, and may leave it.
		toast.ok(
			approve ? `Approved. The incident's story will say how ${call.tool} went.` : 'Rejected. The responder has been told.'
		);
		ondecided?.();
		await shared.waiting.refresh();
	}
</script>

<article bind:this={article} aria-label="Approve {call.tool}">
	{#if call.approvalWords}<p class="mb-1 text-lg font-semibold break-words">{visible(call.approvalWords)}</p>{/if}
	<p class="mb-2 text-ink-2">
		{call.actor.kind === 'agent' ? 'The responder wants to run' : 'A connected agent wants to run'}
	</p>
	<RequestedAction call={{ ...call, approvalAction: action }} />
	{#if call.approvalClaim}
		<p class="mt-3 border-l-3 border-line-strong pl-3 break-words whitespace-pre-line">{visible(call.approvalClaim)}</p>
	{/if}
	<p class="mt-3 text-sm text-ink-2">
		{call.decisionWhy ? visible(call.decisionWhy) : 'Policy asks for a person here.'}
		{#if call.expiresAt}The request expires <Time at={call.expiresAt} />.{/if}
	</p>
	{#if refused}
		<Notice tone="warn" live title="Your answer wasn't taken" class="mt-3">
			{refused.why}
			{#if over}<p class="mt-1">How it is now: <CallStatus call={over} /></p>{/if}
		</Notice>
	{/if}

	{#if unsigned}
		<Notice tone={unsigned.now ? 'warn' : 'bad'} live class="mt-3">{unsigned.message}</Notice>
		{#if unsigned.tried}<div class="mt-3"><NoPasskey signedIn /></div>{/if}
	{/if}

	{#if needsAdmin(call)}
		<p class="mt-3 font-medium">Only an admin can approve this.{session.can('responder') ? ' You can reject it.' : ''}</p>
	{/if}
	{#if rejecting}
		<Field
			label="Tell the responder why"
			optional
			help={call.tool === 'run_command' && call.adminOnly
				? "It can't ask for a rejected key again in this incident, even if you say so here. To let it, send it a message in the incident afterwards."
				: undefined}
			class="mt-4"
		>
			<Textarea bind:value={comment} rows={2} autofocus />
		</Field>
		<div class="mt-3 flex flex-wrap gap-2.5">
			<Button look="danger" needs="responder" {blocked} onclick={() => decide(false)}>Reject it</Button>
			<Button look="quiet" onclick={() => void back()}>Back</Button>
		</div>
	{:else}
		<div class="mt-4 flex flex-wrap gap-2.5">
			<Button
				look="call"
				needs={call.adminOnly ? 'admin' : 'responder'}
				class="min-w-32"
				disabled={!action}
				{blocked}
				{...elsewhere ? { href: elsewhere } : { onclick: () => decide(true) }}
			>
				Approve
			</Button>
			{#if onsimilar && !call.once && !elsewhere}<Button
					needs="responder"
					disabled={!call.approvalAction}
					{blocked}
					onclick={onsimilar}
				>
					Approve similar
				</Button>{/if}
			<Button needs="responder" {blocked} data-reject class="min-w-24" onclick={() => void (rejecting = true)}>Reject</Button>
		</div>
		{#if session.me.signingInForce && session.can('responder')}
			<PasskeyPlace address={session.me.passkeyAddress ?? ''} class="mt-3 text-sm text-ink-2" />
		{/if}
		{#if !onsimilar && !call.once && !elsewhere}
			<Checkbox
				bind:checked={again}
				disabled={deciding}
				label="Don't ask again for exactly this during this incident"
				class="mt-3.5"
			/>
		{/if}
	{/if}
</article>
