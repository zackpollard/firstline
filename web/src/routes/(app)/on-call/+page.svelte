<script lang="ts">
	import { resolve } from '$app/paths';
	import type { OnCall } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { listed } from '#lib/format.ts';
	import { hoursInWords } from '#lib/people/hours.ts';
	import { policyOf, usersOf } from '#lib/people/ladder.ts';
	import { onCall } from '#lib/people/on-call.svelte.ts';
	import { nextTurn, turnAt } from '#lib/people/schedule.ts';
	import { momentIn, zoneName } from '#lib/people/zoned.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Empty, Loadable, localTimezone, PageTitle, Person, Section, Select, Tabs } from '#lib/ui/index.ts';
	import Ladder from './Ladder.svelte';

	const oncall = onCall();
	let kind = $state<'normal' | 'urgent'>('normal');
	/** The policy to look at. Empty is the default one. */
	let through = $state('');
	/** What a page can be about, when some components have a policy of their own. */
	const subjects = (data: OnCall) =>
		data.policies.flatMap((policy) => {
			const its = policy.isDefault ? [] : usersOf(policy.id, shared.components.data ?? []);
			return its.length ? [{ value: policy.id, label: listed(its.map((c) => c.name)) }] : [];
		});

	const me = $derived(shared.users.data?.find((u) => u.id === session.user.id) ?? session.user);
	const link = 'link';

	const myTurns = (data: OnCall) =>
		data.rotas.flatMap((rota) => {
			const turn = nextTurn(rota, data.overrides, me.id, slowClock.now);
			return turn || rota.members.includes(me.id) ? [{ rota, turn, on: !!turn && turn.from <= slowClock.now }] : [];
		});
</script>

<PageTitle title="Right now · On call" />
<Loadable from={oncall}>
	{#snippet children(data)}
		{const { policy, now } = $derived(policyOf(data, through))}
		{const others = $derived(subjects(data))}
		<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[1fr_20rem]">
			<Section title="If a page went out now">
				{#snippet actions()}
					{#if others.length}
						<Select
							label="What it's about"
							bind:value={() => (others.some((o) => o.value === through) ? through : ''), (id) => (through = id)}
							options={[
								{ value: '', label: 'About most components' },
								...others.map((o) => ({ ...o, label: `About ${o.label}` }))
							]}
							class="max-w-72 max-sm:w-full"
						/>
					{/if}
				{/snippet}
				<Tabs
					bind:value={kind}
					label="Kind of page"
					tabs={[
						{ value: 'normal', label: 'One that can wait' },
						{ value: 'urgent', label: 'An urgent one' }
					]}
				>
					{#snippet children(chosen)}<Ladder oncall={data} {policy} {now} urgent={chosen === 'urgent'} />{/snippet}
				</Tabs>
				<p class="mt-5 max-w-prose text-sm text-ink-2">
					{#if policy.id}This follows the escalation policy <a class={link} href={resolve('on-call/escalation')}>
							{policy.name}
						</a>.
					{:else}There's no default escalation policy, so Firstline pages every admin.
						<a class={link} href={resolve('on-call/escalation')}>Set one up</a> to choose who comes first.{/if}
					{#if others.length}A page goes through the policy of the component that's most likely the cause.{/if}
					What counts as urgent is in the <a class={link} href={resolve('settings/paging')}>paging settings</a>.
				</p>
			</Section>

			<div class="space-y-10">
				<Section title="You">
					<dl class="space-y-4">
						<div>
							<dt class="text-sm text-ink-2">On call</dt>
							<dd>
								{#each myTurns(data) as { rota, turn, on } (rota.id)}
									<p>
										{#if !turn}No turn on {rota.name} for now
										{:else if on}<strong>Now</strong>, on {rota.name}, until {momentIn(turn.to, localTimezone, slowClock.now)}
										{:else}Next on {rota.name} from {momentIn(turn.from, localTimezone, slowClock.now)}{/if}
									</p>
								{:else}
									<p>You're not on a rota.</p>
								{/each}
							</dd>
						</div>
						<div>
							<dt class="text-sm text-ink-2">Your hours, in {zoneName(me.timezone)}</dt>
							<dd>{hoursInWords(me.hours)}. <a class={link} href={resolve('me')}>Change</a></dd>
						</div>
						<div>
							<dt class="text-sm text-ink-2">How you're reached</dt>
							<dd><a class={link} href={resolve('on-call/channels')}>Your channels</a></dd>
						</div>
					</dl>
				</Section>

				<Section title="Rotas">
					{#if data.rotas.length}
						<ul class="-mt-1 divide-y divide-line">
							{#each data.rotas as rota (rota.id)}
								{const turn = $derived(turnAt(rota, data.overrides, slowClock.now))}
								{const next = $derived(turn && turnAt(rota, data.overrides, turn.to))}
								<li class="py-2.5">
									<a class="link text-sm text-ink-2" href="{resolve('on-call/rotas')}#{rota.slug}">{rota.name}</a>
									{#if turn?.userId}
										<p class="font-semibold"><Person id={turn.userId} /></p>
										<p class="text-sm text-ink-2">
											until {momentIn(turn.to, localTimezone, slowClock.now)}{#if next?.userId && next.userId !== turn.userId},
												then {names.user(next.userId)}{/if}
										</p>
									{:else}
										<p>
											Nobody{#if turn}, until {momentIn(turn.to, localTimezone, slowClock.now)}{/if}
										</p>
									{/if}
								</li>
							{/each}
						</ul>
					{:else}
						<Empty title="No rotas yet">
							Share paging between people by <a class={link} href={resolve('on-call/rotas')}>adding a rota</a>.
						</Empty>
					{/if}
				</Section>
			</div>
		</div>
	{/snippet}
</Loadable>
