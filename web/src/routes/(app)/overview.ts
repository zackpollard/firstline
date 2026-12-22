import type {
	Channel,
	Component,
	Incident,
	Maintenance,
	OnCall,
	Overview,
	Page,
	PageDelivery,
	Run,
	Runner,
	Settings,
	Source
} from '#lib/api/index.ts';
import { compareTimes, duration, listed, plural } from '#lib/format.ts';
import { reachNews, type ReachNews } from '#lib/needs/reach.ts';
import { ladder, policyOf, usersOf } from '#lib/people/ladder.ts';
import { severityRank } from '#lib/room/incident.ts';
import type { Shape, Tone } from '#lib/words.ts';

/** The answer to "is anything wrong?", for the top of the page. */
export interface Answer {
	says: string;
	/** A second, smaller sentence, such as what else is slow or being worked on. */
	also: string;
	shape: Shape;
	tone: Tone;
}

export function isAnythingWrong({
	components,
	incidents,
	maintenance
}: Pick<Overview, 'components' | 'incidents' | 'maintenance'>): Answer {
	const down = named(components, 'outage');
	const poor = named(components, 'degraded');
	const paused = named(components, 'maintenance');
	const working = paused.length ? `${listed(paused)} ${paused.length === 1 ? 'is' : 'are'} under maintenance.` : '';

	if (down.length) {
		const also = poor.length ? `${listed(poor)} ${poor.length === 1 ? 'is' : 'are'} degraded.` : working;
		return { says: `${listed(down)} ${down.length === 1 ? 'is' : 'are'} down.`, also, shape: 'stop', tone: 'bad' };
	}
	if (poor.length) {
		return { says: `${listed(poor)} ${poor.length === 1 ? 'is' : 'are'} degraded.`, also: working, shape: 'warn', tone: 'warn' };
	}
	// An incident can be about something that no component shows, or about something that has recovered.
	const watched = incidents.filter((i) => i.status === 'monitoring').length;
	if (incidents.length > watched) {
		const open = incidents.length;
		return {
			says: `${plural(open, 'incident')} ${open === 1 ? 'is' : 'are'} open.`,
			also: components.length ? 'Every component works.' : '',
			shape: 'warn',
			tone: 'warn'
		};
	}
	if (!components.length) {
		return {
			says: 'There are no components yet.',
			also: 'Add what you run, and say what checks it.',
			shape: 'unknown',
			tone: 'idle'
		};
	}
	const began = maintenance.some((m) => m.status === 'active');
	return {
		says: 'Everything works.',
		also: watched
			? `${plural(watched, 'incident')} ${watched === 1 ? 'looks' : 'look'} fixed and ${watched === 1 ? 'is' : 'are'} being watched.`
			: working || (began ? 'Planned work is under way.' : ''),
		shape: 'ok',
		tone: 'ok'
	};
}

/** What's in a state, with what matters most first. */
function named(components: readonly Component[], status: Component['status']): string[] {
	return components
		.filter((c) => c.status === status)
		.toSorted((a, b) => Number(b.critical) - Number(a.critical) || Number(b.public) - Number(a.public) || a.position - b.position)
		.map((c) => c.name);
}

/** A page that got through to nobody, or that nobody answered. Nothing else on the overview matters as much. */
export interface Unheard {
	page: Page;
	incident: Incident | undefined;
	news: ReachNews;
}

/** The pages that nobody has heard, about the worst incident first. One that waits for working hours isn't among them. */
export function unheard(
	pages: readonly Page[],
	/** Undefined while it isn't known how a page's messages went. */
	deliveriesOf: (page: Page) => readonly PageDelivery[] | undefined,
	incidents: readonly Incident[],
	now: number
): Unheard[] {
	return pages
		.filter((page) => page.status !== 'held')
		.flatMap((page) => {
			const incident = incidents.find((i) => i.id === page.incidentId);
			const news = reachNews(page, deliveriesOf(page), now, incident ? `#${incident.number}` : 'an incident');
			return news ? [{ page, incident, news }] : [];
		})
		.sort((a, b) => rankOf(b.incident) - rankOf(a.incident) || compareTimes(a.page.createdAt, b.page.createdAt));
}

const rankOf = (incident: Incident | undefined) => (incident ? severityRank[incident.severity] : 0);

/** Open incidents that no responder works on and no person has. Nothing happens on them. */
export function unattended(incidents: readonly Incident[], runs: readonly Run[]): Incident[] {
	return incidents.filter((i) => i.ownerKind !== 'user' && !runs.some((run) => run.incidentId === i.id && !run.endedAt));
}

/** Something missing in the setup that would hurt during an incident, with where to put it right. */
export interface Gap {
	id: string;
	says: string;
	fix: string;
	to: 'responder' | 'responder/runners' | 'signals' | 'signals/checks' | 'components' | 'on-call' | 'on-call/escalation' | 'me';
	tone: 'bad' | 'warn' | 'idle';
	/** Only an admin can put it right. */
	admin: boolean;
	/** It matters to people who can't put it right, too. */
	everyone: boolean;
}

export interface Setup {
	overview: Pick<Overview, 'components' | 'unmapped' | 'responder'>;
	settings: Pick<Settings, 'responder'> | undefined;
	/** The channels of whoever is looking. */
	channels: readonly Channel[] | undefined;
	onCall: OnCall | undefined;
	runners: readonly Runner[] | undefined;
	now: number;
}

const OFFLINE_MS = 10 * 60_000;

/** What isn't loaded yet isn't a gap, so nothing here is claimed too early. The worst comes first. */
export function gaps({ overview, settings, channels, onCall, runners, now }: Setup): Gap[] {
	const found: Gap[] = [];
	const admin = { admin: true, everyone: true };
	const mine = { admin: false, everyone: false, to: 'me' as const };

	const { responder } = overview;
	if (settings && !settings.responder.enabled) {
		const says = 'The responder is turned off, so every incident waits for a person.';
		found.push({ id: 'off', says, fix: 'Turn it on', to: 'responder', tone: 'warn', ...admin });
	} else if (!responder.ready) {
		const says = `The responder can't take incidents. ${responder.problem ?? "It isn't set up yet."}`;
		found.push({ id: 'not-ready', says, fix: 'Set it up', to: 'responder', tone: 'bad', ...admin });
	}

	if (channels) {
		const on = channels.filter((c) => c.enabled);
		if (!on.length) {
			const says = "Firstline can't reach you. You have no way to be paged.";
			found.push({ id: 'unreachable', says, fix: 'Add one', tone: 'bad', ...mine });
		}
		for (const channel of on) {
			if (channel.lastError) {
				const says = `“${channel.name}” didn't reach you last time: ${channel.lastError}`;
				found.push({ id: channel.id, says, fix: 'Look at it', tone: 'bad', ...mine });
			} else if (!channel.testedAt) {
				found.push({
					...{ id: channel.id, says: `Nobody has tested whether “${channel.name}” reaches you.`, fix: 'Test it' },
					...{ tone: 'idle' as const, ...mine }
				});
			}
		}
	}

	if (onCall) {
		for (const id of [null, ...onCall.policies.filter((p) => !p.isDefault).map((p) => p.id)]) {
			const about = id && listed(usersOf(id, overview.components).map((c) => c.name));
			if (about === '') continue; // Nothing uses it.
			const { policy, now: today } = policyOf(onCall, id);
			const people = today.steps.flatMap((step) => step.people);
			const reaches = ladder(policy, today, true).some((rung) => rung.after !== null);
			const where = about ? ` about ${about}` : '';
			const at = { to: about ? ('on-call/escalation' as const) : ('on-call' as const), fix: 'See who is on call', ...admin };
			if (!reaches && today.steps.length) {
				const says = about
					? `Nobody in the escalation policy ${policy.name} can be paged, so nobody would hear about ${about}.`
					: 'Nobody on call can be paged, so nobody would hear about an incident.';
				found.push({ id: about ? `nobody-${policy.id}` : 'nobody', says, tone: 'bad', ...at });
			} else if (people.length && people.every((p) => !p.channels)) {
				const says = `Only urgent pages reach the people on call, so nobody would hear of one that can wait${where}.`;
				found.push({ id: about ? `urgent-only-${policy.id}` : 'urgent-only', says, tone: 'warn', ...at });
			}
		}
		if (!onCall.policies.some((p) => p.isDefault)) {
			const says = onCall.policies.length
				? "There's no default escalation policy, so most pages go to all admins at once."
				: "There's no escalation policy, so every page goes to all admins at once.";
			found.push({
				...{ id: 'policy', says, fix: 'Make one' },
				to: 'on-call/escalation',
				tone: 'warn',
				admin: true,
				everyone: false
			});
		}
	}

	for (const runner of runners ?? []) {
		const gone = runner.lastSeenAt ? now - Date.parse(runner.lastSeenAt) : 0;
		if (runner.online || runner.revokedAt || gone < OFFLINE_MS) continue;
		const says = `The runner on ${runner.name} has been gone for ${duration(gone)}, so the responder can't look at that host.`;
		found.push({ id: runner.id, says, fix: 'Look at it', to: 'responder/runners', tone: 'warn', ...admin });
	}

	if (!overview.components.length) {
		const says = 'There are no components yet. They are what your status page shows.';
		found.push({ id: 'components', says, fix: 'Add the first', to: 'components', tone: 'warn', admin: true, everyone: false });
	}
	if (overview.unmapped) {
		const one = overview.unmapped === 1;
		const says = `${plural(overview.unmapped, 'check')} ${one ? 'belongs' : 'belong'} to no component, so the status page doesn't know about ${one ? 'it' : 'them'}.`;
		found.push({ id: 'unmapped', says, fix: 'Sort them', to: 'signals/checks', tone: 'idle', admin: true, everyone: false });
	}

	const order = { bad: 0, warn: 1, idle: 2 };
	return found.sort((a, b) => order[a.tone] - order[b.tone]);
}

/** One thing to do in a new install. */
export interface FirstStep {
	title: string;
	why: string;
	go: string;
	to: 'signals/monitors' | 'components' | 'me' | 'responder' | 'responder/runners';
	done: boolean;
}

/** What to do first in a new install. What isn't loaded yet counts as still to do. */
export function firstSteps({
	overview,
	settings,
	channels,
	runners,
	sources
}: {
	overview: Pick<Overview, 'components' | 'unmapped' | 'responder'>;
	settings: Pick<Settings, 'responder'> | undefined;
	channels: readonly Channel[] | undefined;
	runners: readonly Runner[] | undefined;
	sources: readonly Source[] | undefined;
}): FirstStep[] {
	return [
		{
			title: 'Say what to watch',
			why: 'Websites, machines and jobs. Bring them in from Uptime Kuma or Healthchecks, or connect what else already checks things.',
			go: 'Add monitors',
			to: 'signals/monitors',
			// Firstline is a source too, and is heard once it has a monitor.
			done: !!sources?.some((s) => s.kind !== 'builtin' || s.lastSeenAt) || overview.unmapped > 0
		},
		{
			title: 'Add what people use',
			why: 'Such as Photos or Mail, and the hosts they run on. This is what your status page shows.',
			go: 'Add components',
			to: 'components',
			done: overview.components.length > 0
		},
		{
			title: 'Say how to reach you',
			why: 'A notification on your phone, a call, an email. Send yourself a test, so you know it wakes you.',
			go: 'Add a channel',
			to: 'me',
			done: !!channels?.some((c) => c.enabled && !c.lastError)
		},
		{
			title: 'Set up the responder',
			why: 'The AI agent that takes every incident first. It starts in observe mode, where it only looks and suggests.',
			go: 'Set it up',
			to: 'responder',
			done: !!settings?.responder.enabled && overview.responder.ready
		},
		{
			title: 'Let it look at your hosts',
			why: 'One command on each host. Without it the responder only knows what alerts tell it.',
			go: 'Enrol a host',
			to: 'responder/runners',
			done: !!runners?.some((r) => !r.revokedAt)
		}
	];
}

/** What the first steps don't say already: things that were set up and don't work. */
export function besidesFirstSteps(found: readonly Gap[]): Gap[] {
	const told = ['components', 'unreachable', 'off', 'not-ready', 'policy'];
	// Without a channel of their own it's the same thing to do.
	if (found.some((gap) => gap.id === 'unreachable')) told.push('nobody');
	return found.filter((gap) => !told.includes(gap.id));
}

/** Whether someone could be paged at all: responders and admins, and anyone who's on a rota, covers on one or is in a policy. */
export function mayBePaged(user: { id: string; role: 'viewer' | 'responder' | 'admin' }, onCall: OnCall | undefined): boolean {
	if (user.role !== 'viewer') return true;
	const named = onCall?.policies.some((p) => p.steps.some((s) => s.targets.some((t) => t.kind === 'user' && t.id === user.id)));
	const onRota = onCall?.rotas.some((r) => r.members.includes(user.id)) || onCall?.overrides.some((o) => o.userId === user.id);
	return !!named || !!onRota;
}

/** Planned work in the order it matters: what's under way, then what's next. */
export function planned(maintenance: readonly Maintenance[]): Maintenance[] {
	return maintenance
		.filter((m) => m.status === 'active' || m.status === 'scheduled')
		.toSorted((a, b) => Number(b.status === 'active') - Number(a.status === 'active') || compareTimes(a.startsAt, b.startsAt));
}
