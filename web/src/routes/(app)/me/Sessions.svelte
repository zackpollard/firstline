<!-- The browsers someone is signed in with, each of which they can sign out from here. -->
<script lang="ts">
	import Laptop from '@lucide/svelte/icons/laptop';
	import Smartphone from '@lucide/svelte/icons/smartphone';
	import { api, call, type Session } from '#lib/api/index.ts';
	import type { Resource } from '#lib/data/index.ts';
	import { compareTimes } from '#lib/format.ts';
	import { deviceName, handheld } from '#lib/people/devices.ts';
	import { session as signedIn } from '#lib/session.svelte.ts';
	import { Button, confirm, Loadable, Time, toast } from '#lib/ui/index.ts';

	let { sessions }: { sessions: Resource<Session[]> } = $props();

	// The API doesn't say which session asks, so this is the likeliest: the same browser, seen last.
	const here = $derived(
		(sessions.data ?? [])
			.filter((s) => s.userAgent === navigator.userAgent)
			.toSorted((a, b) => compareTimes(b.lastSeenAt, a.lastSeenAt))[0]?.id
	);
	const sorted = $derived(
		(sessions.data ?? []).toSorted(
			(a, b) => Number(b.id === here) - Number(a.id === here) || compareTimes(b.lastSeenAt, a.lastSeenAt)
		)
	);

	async function end(it: Session) {
		await call(api.DELETE('/api/v1/me/sessions/{id}', { params: { path: { id: it.id } } }));
		toast.ok(`${deviceName(it.userAgent)} is signed out.`);
		await sessions.refresh();
	}
	const signOut = (it: Session) =>
		confirm({
			title: `Sign out ${deviceName(it.userAgent)}?`,
			body: 'It has to sign in again to see anything. Pages still arrive there if you set it up for them.',
			action: 'Sign out',
			run: () => end(it)
		});
	const others = $derived(sorted.filter((s) => s.id !== here));
	const signOutOthers = () =>
		confirm({
			title: `Sign out the ${others.length} others?`,
			body: 'Every browser but this one has to sign in again.',
			action: 'Sign them out',
			run: async () => {
				for (const it of others) await call(api.DELETE('/api/v1/me/sessions/{id}', { params: { path: { id: it.id } } }));
				toast.ok('The others are signed out.');
				await sessions.refresh();
			}
		});
</script>

<Loadable from={sessions} rows={2}>
	{#snippet children()}
		<ul class="divide-y divide-line border-y border-line">
			{#each sorted as it (it.id)}
				{const Icon = $derived(handheld(it.userAgent) ? Smartphone : Laptop)}
				<li class="flex flex-wrap items-center gap-x-5 gap-y-2 py-3.5">
					<Icon class="size-5 shrink-0 text-ink-2 max-sm:hidden" />
					<div class="min-w-0 flex-1 basis-56">
						<p class="font-semibold">
							{deviceName(it.userAgent)}{#if it.id === here}<span
									class="ml-2 rounded-sm bg-sunken px-1.5 py-0.5 text-sm font-normal"
								>
									This one, most likely
								</span>{/if}
						</p>
						<p class="text-sm text-ink-2">Used <Time at={it.lastSeenAt} />, signed in <Time at={it.createdAt} /></p>
					</div>
					{#if it.id === here}<Button size="small" onclick={() => signedIn.signOut()}>Sign out here</Button>
					{:else}<Button size="small" onclick={() => signOut(it)}>Sign out</Button>{/if}
				</li>
			{/each}
		</ul>
		{#if here && others.length > 1}<div class="mt-4">
				<Button size="small" onclick={signOutOthers}>Sign out all the others</Button>
			</div>{/if}
	{/snippet}
</Loadable>
