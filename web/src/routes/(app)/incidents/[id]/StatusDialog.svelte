<!-- Moves an incident on, with an update for outsiders at the same time. Resolving is refused while checks still fail. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, ApiError, call } from '#lib/api/index.ts';
	import { visible } from '#lib/format.ts';
	import { resolvingEnds } from '#lib/room/incident.ts';
	import { onceResolved } from '#lib/room/public.ts';
	import { Checkbox, Choice, Dialog, Field, Form, form, Notice, Textarea, toast } from '#lib/ui/index.ts';
	import { options, word } from '#lib/words.ts';
	import PrivateWarning from '#lib/parts/PrivateWarning.svelte';
	import PublicPreview from '#lib/room/PublicPreview.svelte';
	import { useRoom } from './room.svelte.ts';

	type To = 'investigating' | 'identified' | 'monitoring' | 'resolved';
	let { to, onclose }: { to?: To; onclose: () => void } = $props();
	const room = useRoom();

	const now = room.incident.status;
	const next: Record<typeof now, To> = {
		triggered: 'investigating',
		investigating: 'identified',
		identified: 'monitoring',
		monitoring: 'resolved',
		resolved: 'resolved'
	};

	/** Set when the server refused because of a check that fails by now and wasn't on this page yet. */
	let refused = $state(false);
	const move = form({ status: untrack(() => to) ?? next[now], update: '', reason: '' }, async ({ status, update, reason }) => {
		try {
			const incident = await call(
				api.POST('/api/v1/incidents/{id}/status', {
					params: { path: { id: room.id } },
					body: {
						status,
						...(update.trim() && room.incident.public && { update }),
						...(reason.trim() && { reason }),
						...(status === 'resolved' && wrong && { clearChecks: room.failing.map((check) => check.id) })
					}
				})
			);
			toast.ok(status === 'resolved' ? `#${room.incident.number} is resolved.` : `The status is ${label(status)} now.`);
			await room.changed(incident);
		} catch (error) {
			if (status === 'resolved' && error instanceof ApiError && error.status === 409) {
				refused = true;
				void room.refresh();
			}
			// The server calls it the body of the update.
			throw error instanceof ApiError ? error.withFields((field) => (field === 'body' ? 'update' : field)) : error;
		}
	});

	// "The checks are wrong" is said about the checks on screen. If others fail by now, it has to be said again.
	const failing = $derived(room.failing.map((check) => `${check.id} ${check.stateSince}`).join());
	let saidWrong = $state<string>();
	const wrong = $derived(saidWrong !== undefined && saidWrong === failing);
	const changed = $derived(saidWrong !== undefined && !wrong && room.failing.length > 0);

	const label = (status: To) => word('incidentStatus', status).label.toLowerCase();
	const resolving = $derived(move.values.status === 'resolved');
	const ends = $derived(resolving ? resolvingEnds({ ...room.room, byHand: room.byHand }) : []);
	const blocked = $derived(resolving && !wrong && room.failing.length > 0);
	const choices = options('incidentStatus')
		.filter((o) => o.value !== 'triggered')
		.map((o) => ({
			...o,
			value: o.value as To,
			label: o.value === now ? `${o.label} (now)` : o.label,
			disabled: o.value === now
		}));
</script>

<Dialog open title={to === 'resolved' ? `Resolve #${room.incident.number}?` : 'Where does it stand?'} {onclose}>
	<Form
		of={move}
		submit={resolving ? 'Resolve incident' : `Move to ${label(move.values.status)}`}
		ondone={onclose}
		oncancel={onclose}
	>
		{#if to !== 'resolved'}
			<Field name="status" label="Status" group><Choice bind:value={move.values.status} options={choices} /></Field>
		{/if}

		{#if resolving && (room.failing.length || refused)}
			<Notice tone="bad" title={room.failing.length === 1 ? 'A check still fails' : 'Checks still fail'}>
				{#if room.failing.length}
					<ul class="mt-1.5 space-y-1.5">
						{#each room.failing as check (check.id)}
							<li><span class="font-semibold text-ink">{visible(check.name)}</span><br />{visible(check.summary)}</li>
						{/each}
					</ul>
				{/if}
				{#if changed}<p class="mt-2 font-semibold text-ink" role="alert">
						This list has changed since you said that the checks are wrong. Look at it again.
					</p>{/if}
				<p class="mt-2">An incident can't be resolved while its checks say that something is wrong.</p>
				<Checkbox
					bind:checked={() => wrong, (yes) => (saidWrong = yes ? failing : undefined)}
					label="{room.failing.length === 1 ? 'This check is' : 'These checks are'} wrong. Resolve it anyway"
					help="They count as unknown until their next signal. If that says it's broken, a new incident opens."
					class="mt-3 text-ink"
				/>
			</Notice>
		{/if}
		{#if ends.length}
			<div>
				<p class="font-semibold">Resolving it also means:</p>
				<ul class="mt-1 list-[square] space-y-1 pl-5 marker:text-ink-3">
					{#each ends as end (end)}<li>{end}</li>{/each}
				</ul>
			</div>
		{/if}

		{#if room.incident.public}
			<Field name="update" label="Tell outsiders" optional help="Posted on the status page with the new status.">
				<Textarea bind:value={move.values.update} rows={2} />
			</Field>
			<PrivateWarning text={move.values.update} />
			{#if move.values.update.trim()}
				<PublicPreview
					incident={resolving ? onceResolved(room.incident) : room.incident}
					status={move.values.status}
					text={move.values.update}
				/>
			{/if}
		{/if}
		<Field name="reason" label="Note for the story" optional help="Only people signed in here and the responder see it.">
			<Textarea bind:value={move.values.reason} rows={2} />
		</Field>
		{#if blocked}
			<p class="text-sm text-ink-2">Firstline will refuse this until the checks recover, or until you say they're wrong.</p>
		{/if}
	</Form>
</Dialog>
