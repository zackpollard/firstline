<!-- What happens to a page that goes out this minute, step by step, with the minutes it takes. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { EscalationPolicy, OnCall, OnCallNow, OnCallPerson } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { dotted, listed, plural, spokenDuration } from '#lib/format.ts';
	import { hoursAt } from '#lib/people/hours.ts';
	import { ladder, type Rung } from '#lib/people/ladder.ts';
	import { momentIn, sameClock, timeIn, cityOf } from '#lib/people/zoned.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Glyph, localTimezone, Notice, Person } from '#lib/ui/index.ts';

	interface Props {
		oncall: OnCall;
		policy: EscalationPolicy;
		now: OnCallNow;
		urgent: boolean;
	}
	let { oncall, policy, now, urgent }: Props = $props();

	const rungs = $derived(ladder(policy, now, urgent));
	const told = $derived(rungs.filter((rung) => rung.after !== null));
	const first = $derived(told[0]);
	/** Nobody is told of this page, but they would be of an urgent one. */
	const unheard = $derived(!first && rungs.some((rung) => rung.people.some((p) => p.state === 'urgent-only')));
	const called = (rung: Rung) =>
		listed(
			rung.people.filter((p) => p.state === 'paged').map((p) => names.user(p.userId)),
			4
		);
	const waiting = $derived(!urgent && now.heldUntil ? Date.parse(now.heldUntil) : undefined);
	const back = $derived(
		rungs.flatMap((rung) => rung.people).find((p) => p.nextHours && p.nextHours === now.heldUntil) as OnCallPerson | undefined
	);
	const rota = (id: string | null) => oncall.rotas.find((r) => r.id === id)?.name;
	const userOf = (id: string) => shared.users.data?.find((u) => u.id === id);
	/** A rota only has someone on it once its first turn has begun. */
	function whyNobody(step: number): string {
		const ahead = (policy.steps[step]?.targets ?? [])
			.flatMap((target) => oncall.rotas.filter((r) => target.kind === 'rota' && r.id === target.id))
			.filter((r) => Date.parse(r.startsAt) > slowClock.now);
		if (!ahead.length) return 'Its rota is empty, or the people in it are disabled.';
		return ahead
			.map((r) => `The first turn of ${r.name} starts at ${momentIn(Date.parse(r.startsAt), localTimezone, slowClock.now)}.`)
			.join(' ');
	}
	const isMe = (id: string) => id === session.user.id;

	/** "22:24 in New York", for people whose clock says something else. */
	function clockOf(person: OnCallPerson): string {
		const zone = userOf(person.userId)?.timezone;
		return !zone || sameClock(zone, localTimezone, slowClock.now) ? '' : `${timeIn(slowClock.now, zone)} in ${cityOf(zone)}`;
	}
	function hoursOf(person: OnCallPerson): string {
		const user = userOf(person.userId);
		if (!user) return '';
		if (!person.inHours)
			return person.nextHours ? `Off until ${momentIn(Date.parse(person.nextHours), localTimezone, slowClock.now)}` : 'Off';
		if (!user.hours.length) return 'Any time';
		const until = hoursAt(user.hours, user.timezone, slowClock.now).changes;
		return until ? `In hours until ${momentIn(until, localTimezone, slowClock.now)}` : 'In hours';
	}
</script>

<p class="sign text-2xl text-balance">
	{#if waiting !== undefined}
		It waits until {momentIn(waiting, localTimezone, slowClock.now)}{#if back}, when {names.user(back.userId)} is back{/if}
	{:else if first}
		{called(first)}
		{first.people.filter((p) => p.state === 'paged').length > 1
			? 'are'
			: isMe(first.people.find((p) => p.state === 'paged')!.userId)
				? '(you) is'
				: 'is'} told first
	{:else}
		Nobody can be told
	{/if}
</p>
<p class="mt-1.5 max-w-prose text-ink-2">
	{#if waiting !== undefined}
		Everyone in the policy is outside their hours. The responder carries on meanwhile. An urgent page doesn't wait.
	{:else if first}
		{#if urgent}Urgent pages ignore hours, so everybody below is told, in this order.
		{:else}People outside their hours are passed over, without waiting for them.{/if}
	{:else}
		{unheard ? 'Only urgent pages reach the people below, so this one' : "Nobody below has a channel that's on, so a page"} would reach
		no one.
	{/if}
</p>
{#if !first && waiting === undefined}
	<Notice tone="bad" class="mt-4">
		{unheard ? 'Let a channel of at least one of them take every page.' : 'Add a channel for at least one of them.'}{' '}<a
			class="link font-semibold"
			href={resolve('on-call/channels')}
		>
			Go to channels
		</a>
	</Notice>
{/if}

<ol class="mt-6">
	{#each rungs as rung (rung.step)}
		{const skipped = $derived(rung.after === null)}
		<li class="group grid grid-cols-[4.75rem_1fr] gap-x-5 sm:grid-cols-[6rem_1fr]">
			<div class="pt-0.5 text-right">
				{#if skipped}
					<span class="text-sm text-ink-3">{waiting === undefined ? 'passed over' : `step ${rung.step + 1}`}</span>
				{:else}
					<span class="sign figures text-xl">{rung.after === 0 ? 'At once' : `+${rung.after} min`}</span>
				{/if}
			</div>
			<div class="relative border-l-2 border-line-strong pb-7 pl-6 group-last:pb-1">
				<span
					class={[
						'absolute top-2 -left-[0.4375rem] size-3 rounded-full border-2',
						skipped ? 'border-line-strong bg-ground' : 'border-ink bg-ink'
					]}
				></span>
				{#if rung.people.length}
					<ul class="space-y-3">
						{#each rung.people as person (person.userId)}
							<li class={person.state === 'paged' ? '' : 'text-ink-2'}>
								<p class="flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-lg">
									<span class={person.state === 'paged' ? 'font-semibold' : ''}><Person id={person.userId} /></span>
									{#if person.viaRotaId}<span class="text-base text-ink-2">from {rota(person.viaRotaId) ?? 'a rota'}</span>{/if}
								</p>
								<p class="mt-0.5 text-sm text-ink-2">
									{#if person.state === 'unreachable'}
										<span class="inline-flex items-baseline gap-1.5 font-medium text-bad-text">
											<Glyph shape="stop" class="translate-y-[0.1em] text-bad" />No channel that's on, so nothing reaches {isMe(
												person.userId
											)
												? 'you'
												: 'them'}
										</span>
									{:else if person.state === 'urgent-only'}
										<span class="inline-flex items-baseline gap-1.5 font-medium text-warn-text">
											<Glyph shape="warn" class="translate-y-[0.1em] text-warn" />Only urgent pages reach {isMe(person.userId)
												? 'you'
												: 'them'}, so this one doesn't
										</span>
									{:else}
										{dotted([
											hoursOf(person),
											person.ways ? plural(person.ways, 'channel') : 'Only urgent pages',
											clockOf(person)
										])}
									{/if}
								</p>
							</li>
						{/each}
					</ul>
				{:else}
					<p class="text-ink-2">Nobody. {policy.id ? whyNobody(rung.step) : ''}</p>
				{/if}
			</div>
		</li>
	{/each}
</ol>
{#if told.length && waiting === undefined}
	<p class="mt-4 max-w-prose border-t border-line pt-4 text-ink-2">
		{#if policy.repeat > 1}If nobody acknowledges within {spokenDuration(told.at(-1)!.wait * 60)} after that, it starts again from the
			top, {plural(policy.repeat, 'round')} in all.
		{:else}If nobody acknowledges within {spokenDuration(told.at(-1)!.wait * 60)} after that, it stops.{/if}
		While the incident stays open, a new page goes out 30 minutes later.
	</p>
{/if}
