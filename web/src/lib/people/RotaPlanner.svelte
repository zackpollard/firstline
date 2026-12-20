<!--
  A rota as a wall planner: a row for each week, with everyone's turns as bars from Monday to Sunday.
  Your own turns are solid, and cover is marked. Each bar is a button when `onpick` is given.
-->
<script lang="ts">
	import type { Rota, RotaOverride } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { names } from '#lib/data/index.ts';
	import { session } from '#lib/session.svelte.ts';
	import { weeks, type Turn } from './schedule.ts';
	import { DAY, dayIn, momentIn, startOfDay, wallOf } from './zoned.ts';

	interface Props {
		rota: Pick<Rota, 'id' | 'name' | 'timezone' | 'startsAt' | 'shiftDays' | 'members'>;
		overrides: readonly RotaOverride[];
		count?: number;
		onpick?: ((turn: Turn) => void) | undefined;
	}
	let { rota, overrides, count = 6, onpick }: Props = $props();

	const now = $derived(slowClock.now);
	const rows = $derived(weeks(rota, overrides, now, count));
	const today = $derived(startOfDay(wallOf(now, rota.timezone)));
	const passed = $derived((wallOf(now, rota.timezone) - (rows[0]?.wall ?? 0)) / (7 * DAY));

	const day = (wall: number) => new Date(wall).getUTCDate();
	const month = (wall: number) => new Date(wall).toLocaleDateString(undefined, { month: 'short', timeZone: 'UTC' });
	const first = (id: string) => names.user(id).split(' ')[0]!;
	const spoken = (turn: Turn) => {
		const who = turn.userId ? first(turn.userId) : 'Nobody';
		const from = `${dayIn(turn.from, rota.timezone)} ${momentIn(turn.from, rota.timezone, turn.from)}`;
		const to = `${dayIn(turn.to, rota.timezone)} ${momentIn(turn.to, rota.timezone, turn.to)}`;
		return `${who}${turn.cover ? ' covers' : ''}, ${from} to ${to}`;
	};
</script>

{#snippet face(turn: Turn, roomy: boolean)}
	<span class="truncate">
		{turn.userId ? first(turn.userId) : 'Nobody'}
	</span>
	{#if turn.cover && roomy}<span class="shrink-0 text-xs font-normal max-sm:sr-only">covers</span>{/if}
{/snippet}

<div class="select-none" role="group" aria-label="Schedule of {rota.name}, {count} weeks">
	<div class="ml-14 grid grid-cols-7 text-sm text-ink-2 max-sm:ml-11" aria-hidden="true">
		{#each ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'] as name (name)}<span class="pb-1">{name}</span>{/each}
	</div>
	<ol>
		{#each rows as week, row (week.wall)}
			<li class="flex border-t border-line">
				<span class="sign figures w-14 shrink-0 pt-1.5 text-ink-2 max-sm:w-11">
					<span class="block leading-tight">{day(week.wall)}</span><span class="block text-sm leading-tight">
						{month(week.wall)}
					</span>
				</span>
				<div class="relative min-w-0 flex-1 py-1.5">
					<div class="absolute inset-0 grid grid-cols-7" aria-hidden="true">
						{#each { length: 7 }, i (i)}
							<span class={['border-l border-line', week.wall + i * DAY === today && 'bg-sunken']}></span>
						{/each}
					</div>
					<div class="relative flex h-11">
						{#each week.parts as turn (turn.from)}
							{const mine = $derived(turn.userId === session.user.id)}
							{const style = $derived([
								'flex h-full min-w-0 items-center gap-1.5 overflow-hidden border px-2 text-left text-sm font-semibold',
								turn.before ? 'border-l-0' : 'rounded-l-md',
								turn.after ? 'border-r-0' : 'rounded-r-md',
								!turn.userId
									? 'border-dashed border-line-strong text-ink-2'
									: turn.to <= now
										? 'border-line bg-ground text-ink-2'
										: mine
											? 'border-ink bg-ink text-ground'
											: 'border-line-strong bg-surface',
								turn.cover &&
									'bg-[repeating-linear-gradient(135deg,transparent_0_6px,color-mix(in_srgb,currentColor_14%,transparent)_6px_8px)]'
							])}
							<div class="h-full px-px" style:width="{turn.width * 100}%">
								{#if onpick && turn.to > now && turn.handle}
									<button
										type="button"
										class={[style, 'w-full hover:brightness-95']}
										aria-label="{spoken(turn)}. Arrange cover"
										onclick={() => onpick(turn)}
									>
										{@render face(turn, turn.width > 0.15)}
									</button>
								{:else}
									<div class={style} role="img" aria-label={spoken(turn)}>
										{@render face(turn, turn.width > 0.15)}
									</div>
								{/if}
							</div>
						{/each}
					</div>
					{#if row === 0 && passed > 0 && passed < 1}
						<span
							class="pointer-events-none absolute inset-y-0 w-0.5 bg-ink outline outline-ground"
							style:left="{passed * 100}%"
							title="Now"
						></span>
					{/if}
				</div>
			</li>
		{/each}
	</ol>
</div>
