<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import { resolve } from '$app/paths';
	import { api, call, type Page } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { names, resource, shared } from '#lib/data/index.ts';
	import { duration, listed, plural, visible } from '#lib/format.ts';
	import { deliveriesOf, headline, incidentOf, needs, reachUnknown } from '#lib/needs/needs.svelte.ts';
	import { reachNews } from '#lib/needs/reach.ts';
	import { whatIsSuggested } from '#lib/people/suggestions.ts';
	import { lasted, mostPressing } from '#lib/room/incident.ts';
	import OpenIncident from '#lib/room/OpenIncident.svelte';
	import { session } from '#lib/session.svelte.ts';
	import { Button, focusIfLost, Glyph, Loadable, Notice, PageTitle, Section, Status, Time, toast } from '#lib/ui/index.ts';
	import { toneMark } from '#lib/ui/tones.ts';
	import FirstSteps from './FirstSteps.svelte';
	import Health from './Health.svelte';
	import { besidesFirstSteps, gaps, isAnythingWrong, mayBePaged, planned, unattended, unheard } from './overview.ts';

	const channels = resource(
		(signal) => call(api.GET('/api/v1/users/{id}/channels', { params: { path: { id: session.user.id } }, signal })),
		{ on: ['settings.changed'] }
	);
	const onCall = resource((signal) => call(api.GET('/api/v1/oncall', { signal })), { on: ['settings.changed'] });

	const group = $derived(needs.groups[0]);
	const waitingFor = $derived(new Set(needs.groups.map((g) => g.incidentId)));
	const where = $derived(group && incidentOf(group.incidentId));

	/** An older question stays with its incident, so that this list never grows long. */
	const later = $derived(
		session.can('responder') ? needs.later.filter((q) => slowClock.now - Date.parse(q.createdAt) < 7 * 24 * 3600_000) : []
	);
	/** Everybody can read them on the Policy page, but here it's only told to somebody who can answer. */
	const suggested = $derived(session.can('admin') ? needs.suggestions : []);

	const pages = $derived(shared.waiting.data?.pages ?? []);
	/** Pages that got through to nobody. They come before everything else here, because then nobody is coming. */
	const lost = $derived(unheard(pages, deliveriesOf, shared.overview.data?.incidents ?? [], slowClock.now));
	/** Pages that may have got through to nobody, because how their messages went didn't load. */
	const unsure = $derived(pages.filter(reachUnknown));
	const held = $derived(pages.find((page) => page.status === 'held'));
	const heldAbout = $derived(held && incidentOf(held.incidentId));

	// Taking the last of them removes the button that had the focus. Reading goes on at the headline then.
	let taken = $state<string>();
	$effect(() => {
		if (!taken || lost.some(({ page }) => page.id === taken)) return;
		taken = undefined;
		focusIfLost(() => document.querySelector('h1'));
	});
	async function take(page: Page) {
		await call(api.POST('/api/v1/pages/{id}/ack', { params: { path: { id: page.id } } }));
		toast.ok("You've got it. Paging has stopped.");
		taken = page.id;
		await Promise.all([shared.waiting.refresh(), shared.overview.refresh()]);
	}
</script>

<PageTitle title="Overview" />

<Loadable from={shared.overview} rows={8}>
	{#snippet children(overview)}
		{const answer = $derived(isAnythingWrong(overview))}
		{const alone = $derived(unattended(overview.incidents, overview.liveRuns))}
		{const work = $derived(planned(overview.maintenance))}
		{const starting = $derived(!overview.components.length && session.can('admin'))}
		{const found = $derived(
			gaps({
				overview,
				settings: shared.settings.data,
				channels: mayBePaged(session.user, onCall.data) ? channels.data : undefined,
				onCall: onCall.data,
				runners: shared.runners.data,
				now: slowClock.now
			}).filter((gap) => session.can('admin') || !gap.admin || gap.everyone)
		)}
		{const missing = $derived(starting ? besidesFirstSteps(found) : found)}

		{const worst = $derived(lost[0])}

		<header class="flex items-start gap-4 md:gap-7">
			<Glyph shape={worst ? 'stop' : answer.shape} class="mt-1 size-12! md:size-24! {toneMark[worst ? 'bad' : answer.tone]}" />
			<div class="min-w-0">
				<h1 tabindex="-1" class="text-4xl md:text-[4.5rem]">{worst ? worst.news.says : answer.says}</h1>
				{#if worst}<p class="sign mt-1.5 text-xl">{answer.says} {answer.also}</p>
				{:else if answer.also}<p class="sign mt-1.5 text-xl text-ink-2">
						{answer.tone === 'idle' && !session.can('admin') ? 'An admin still has to set this up.' : answer.also}
					</p>{/if}

				<div class="mt-4 text-lg">
					{#if worst}
						<div role="alert" class="max-w-prose space-y-2">
							<p>{worst.news.why}</p>
							<p class="font-semibold">
								{session.can('responder') ? worst.news.todo : 'Call someone who can deal with it.'}
							</p>
						</div>
						<div class="mt-4 flex flex-wrap gap-2.5">
							<Button look="call" needs="responder" aria-label="I've got it: {worst.page.title}" onclick={() => take(worst.page)}>
								I've got it
							</Button>
							{#if worst.incident}<Button href={resolve(`incidents/${worst.incident.number}`)}>
									Go to #{worst.incident.number}
								</Button>{/if}
							{#if worst.news.setup}<Button href={resolve('on-call')}>See who is on call</Button>{/if}
						</div>
						{#if needs.count > 1}<p class="mt-3">
								<button type="button" class="link" onclick={() => void (needs.open = true)}>
									See all {needs.count} things that need you
								</button>
							</p>{/if}
					{:else if needs.count && group}
						<p class="font-semibold text-call-text">
							{plural(needs.count, 'thing')}
							{needs.count === 1 ? 'needs' : 'need'} you: {headline(group).charAt(0).toLowerCase()}{headline(group).slice(1)}.
						</p>
						<div class="mt-3">
							{#if needs.groups.length === 1 && where}
								<Button look="call" href={resolve(`incidents/${where.number}`)}>Go to #{where.number}</Button>
							{:else}
								<Button look="call" onclick={() => void (needs.open = true)}>See what it is</Button>
							{/if}
						</div>
					{:else if !needs.sure}
						<p>It isn't known whether anything needs you.</p>
					{:else if needs.total}
						<p>{plural(needs.total, 'thing')} {needs.total === 1 ? 'waits' : 'wait'} for a responder. Nothing needs you.</p>
					{:else if alone.length}
						<p>
							Nothing is asked of you, but nobody is on
							<a href={resolve(`incidents/${alone[0]!.number}`)} class="link font-semibold">
								#{alone[0]!.number}
							</a>{alone.length > 1 ? ` and ${alone.length - 1} more` : ''}.
						</p>
					{:else if !starting}
						<p>Nothing needs you.</p>
					{/if}
					{#if unsure.length}
						<p class="mt-3 max-w-prose text-base">
							It didn't load whether the {unsure.length === 1 ? 'page' : 'pages'} about {listed(
								unsure.map(({ incidentId }) => {
									const incident = incidentOf(incidentId);
									return incident ? `#${incident.number}` : 'an incident';
								})
							)} reached anyone. Firstline keeps trying to find out.
						</p>
					{/if}
					{#if held && !worst}
						<!-- Waiting until morning is what was asked for, but whoever looks now should know that nobody was told. -->
						<p class="mt-3 max-w-prose text-base text-ink-2">
							{reachNews(held, undefined, slowClock.now, heldAbout ? `#${heldAbout.number}` : 'an incident')?.why}
						</p>
					{/if}
				</div>
			</div>
		</header>

		{#if overview.githubProblem}
			<Notice tone="bad" title="Check the GitHub connection" class="mt-8">{overview.githubProblem}</Notice>
		{/if}

		{#if overview.configProblem}
			<Notice tone="bad" title="Your config files have a problem" class="mt-8">
				<p class="my-1.5 font-mono text-sm break-words whitespace-pre-wrap text-ink">{visible(overview.configProblem)}</p>
				Nothing in them has been applied since, and Firstline goes on with the last version that worked. Mend the file and it's picked
				up by itself.
			</Notice>
		{/if}

		{#if overview.providerProblem}
			<Notice tone="bad" title="Firstline can't use some of what's set up" class="mt-8">
				<p class="my-1.5 text-sm break-words whitespace-pre-wrap text-ink">{visible(overview.providerProblem)}</p>
				Everything else works. Run a version that has what's missing, bring its plugin back, or remove it where it's set up.
			</Notice>
		{/if}

		{#if starting}
			<div class="mt-10">
				<FirstSteps {overview} settings={shared.settings.data} channels={channels.data} runners={shared.runners.data} />
			</div>
		{/if}

		<div class="mt-10 grid grid-cols-1 gap-x-12 gap-y-10 xl:grid-cols-[minmax(0,5fr)_minmax(0,3fr)]">
			<div class={['min-w-0', starting && !overview.incidents.length && !overview.recent.length && 'hidden']}>
				<Section title="Open incidents" count={overview.incidents.length || undefined}>
					{#snippet actions()}
						<Button size="small" icon={Plus} needs="responder" href={resolve('incidents/new')}>Open an incident</Button>
					{/snippet}
					{#if overview.incidents.length}
						<ul class="border-t border-line-strong">
							{#each mostPressing(overview.incidents, waitingFor) as incident (incident.id)}<OpenIncident {incident} />{/each}
						</ul>
					{:else}
						<p class="text-ink-2">None. They open by themselves when a check fails for long enough.</p>
					{/if}
					{#if overview.recent.length}
						<h3 class="mt-7 mb-1 text-lg">Closed in the last 7 days</h3>
						<ul class="divide-y divide-line border-y border-line">
							{#each overview.recent as incident (incident.id)}
								<li>
									<a
										href={resolve(`incidents/${incident.number}`)}
										class="flex min-h-10 flex-wrap items-center gap-x-3 py-1.5 hover:bg-hover"
									>
										<Status group="severity" value={incident.severity} look="glyph" />
										<span class="min-w-0 flex-1 basis-40 truncate font-medium">{incident.title}</span>
										<span class="text-sm text-ink-2">
											{#if incident.mergedInto}
												Merged into #{incident.mergedInto.number}
											{:else if incident.resolvedAt}
												<Time at={incident.resolvedAt} />, after {duration(lasted(incident))}
											{/if}
										</span>
									</a>
								</li>
							{/each}
						</ul>
					{/if}
					<p class="mt-3"><a href={resolve('incidents')} class="link">All incidents</a></p>
				</Section>
			</div>

			<div class="min-w-0 space-y-10">
				{#if missing.length}
					<Section title="Gaps in the setup" count={missing.length}>
						<ul class="divide-y divide-line border-y border-line">
							{#each missing as gap (gap.id)}
								<li class="flex items-start gap-2.5 py-2.5">
									<Glyph
										shape={gap.tone === 'bad' ? 'stop' : gap.tone === 'warn' ? 'warn' : 'dash'}
										class="mt-[0.28em] {toneMark[gap.tone]}"
									/>
									<p class="min-w-0 flex-1">
										{gap.says}
										{#if !gap.admin || session.can('admin')}
											<a href={resolve(gap.to)} class="link font-semibold whitespace-nowrap">{gap.fix}</a>
										{/if}
									</p>
								</li>
							{/each}
						</ul>
					</Section>
				{/if}

				{#if later.length || suggested.length}
					<Section
						title="When you have time"
						{...later.length && { help: 'The responder would like to know. Your answer helps it next time.' }}
					>
						<ul class="divide-y divide-line border-y border-line">
							{#each later as question (question.id)}
								{const incident = $derived(incidentOf(question.incidentId))}
								<li class="py-2.5">
									<p class="line-clamp-3 wrap-anywhere">{question.body}</p>
									{#if incident}<p class="mt-1">
											<a href="{resolve(`incidents/${incident.number}`)}#later" class="link font-semibold">
												Answer in #{incident.number}
											</a>
										</p>{/if}
								</li>
							{/each}
							{#if suggested.length}
								<li class="py-2.5 wrap-anywhere">
									{visible(whatIsSuggested(suggested))}
									<a href={resolve('responder/policy')} class="link font-semibold whitespace-nowrap">
										{suggested.length === 1 ? 'Look at it' : 'Look at them'}
									</a>
								</li>
							{/if}
						</ul>
					</Section>
				{/if}

				{#if overview.learned?.length}
					<Section title="What the responder learned this week">
						{#each overview.learned as line, i (i)}<p class="mb-2 wrap-anywhere">
								{line.text} <a class="link" href={resolve(`incidents/${line.number}`)}>#{line.number}</a>
							</p>{/each}
					</Section>
				{/if}
				<Section title="Planned work" class={starting && !work.length ? 'hidden' : ''}>
					{#if work.length}
						<ul class="divide-y divide-line border-y border-line">
							{#each work as item (item.id)}
								<li>
									<a href={resolve(`maintenance/${item.id}`)} class="block py-2.5 hover:bg-hover">
										<span class="flex flex-wrap items-baseline justify-between gap-x-4">
											<span class="font-semibold">{item.title}</span>
											<Status group="maintenanceStatus" value={item.status} class="text-sm" />
										</span>
										<span class="block text-ink-2">
											{listed(item.componentIds.map(names.component), 4)},
											{#if item.status === 'active'}until <Time at={item.endsAt} as="full" />{:else}from <Time
													at={item.startsAt}
													as="full"
												/>{/if}
										</span>
									</a>
								</li>
							{/each}
						</ul>
					{:else}
						<p class="text-ink-2">
							Nothing is planned. <a href={resolve('maintenance')} class="link">Plan it</a> before you take something down, and no incident
							opens for it.
						</p>
					{/if}
				</Section>
			</div>

			<Section title="Components" class={starting ? 'hidden' : 'xl:col-span-2'}>
				{#snippet actions()}<Button size="small" look="quiet" href={resolve('components')}>All components</Button>{/snippet}
				{#if overview.components.length}
					<Health components={overview.components} groups={overview.groups} />
				{:else}
					<p class="max-w-prose text-ink-2">
						There are none yet. A component is something people use, such as a website, or something that others need, such as a
						host.
					</p>
				{/if}
			</Section>
		</div>
	{/snippet}
</Loadable>
