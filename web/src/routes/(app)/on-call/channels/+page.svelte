<!-- How each person is reached. Everyone sees their own channels; admins see and manage everybody's. -->
<script lang="ts">
	import { SvelteSet } from 'svelte/reactivity';
	import { page } from '$app/state';
	import { shared } from '#lib/data/index.ts';
	import { hoursInWords } from '#lib/people/hours.ts';
	import ChannelList from '#lib/people/ChannelList.svelte';
	import { zoneName } from '#lib/people/zoned.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Loadable, Managed, PageTitle, Person, Section } from '#lib/ui/index.ts';

	// Past this many, each person's channels load when they're opened.
	const FEW = 8;
	const opened = new SvelteSet<string>();
	const others = $derived(shared.users.data?.filter((u) => u.id !== session.user.id && !u.disabled));
</script>

<PageTitle title="Channels · On call" />
<div class="max-w-4xl space-y-10">
	<Section title="Your channels" help="A page goes to all of them at once. Acknowledging in one place stops the rest.">
		<ChannelList userId={session.user.id} self />
	</Section>

	{#if session.can('admin') && others?.length !== 0}
		<Section title="Everyone else" help="You see these because you're an admin. Others only see their own.">
			<Loadable from={shared.users}>
				{#snippet children()}
					{#each others ?? [] as user (user.id)}
						<details
							id={user.id}
							class="border-t border-line py-1"
							open={(others ?? []).length <= FEW || page.url.hash === `#${user.id}`}
							ontoggle={(event) => {
								if (event.currentTarget.open) opened.add(user.id);
							}}
						>
							<summary class="flex min-h-11 flex-wrap items-center gap-x-4 gap-y-1 py-2">
								<span class="text-lg font-semibold"><Person id={user.id} /></span>
								<span class="text-sm text-ink-2">{hoursInWords(user.hours)}, {zoneName(user.timezone)}</span>
								{#if user.managed}<Managed />{/if}
							</summary>
							{#if opened.has(user.id)}<div class="pb-6 sm:pl-9"><ChannelList userId={user.id} /></div>{/if}
						</details>
					{/each}
				{/snippet}
			</Loadable>
		</Section>
	{/if}
</div>
