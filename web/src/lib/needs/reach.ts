import type { Page, PageDelivery } from '#lib/api/index.ts';
import { nameOf } from '#lib/config/catalog.ts';
import { clockTime, compareTimes, dateAndTime, listed, visible } from '#lib/format.ts';

/** How far a page got that nobody has acknowledged. */
export type Reach =
	| 'held' // nobody is in working hours, so nothing was sent
	| 'asked' // whoever deals with the incident is asked in their chat first, so nothing was sent
	| 'sending' // the first messages are on their way
	| 'reached' // at least one message got through
	| 'failing' // every message so far failed, or keeps failing
	| 'nobody' // there's nobody with a channel to send it to
	| 'missed' // the last round got through to nobody, and the next hasn't started
	| 'unanswered'; // the escalation ended, and nobody answered

/** A new page or round has no messages for a moment. After this long it isn't going to have any. */
const SETTLED_MS = 15_000;

/** Undefined while it isn't known, so that nobody reads too early that a page reached no one. */
export function reachOf(page: Page, deliveries: readonly PageDelivery[] | undefined, now: number): Reach | undefined {
	if (page.status === 'held') return 'held';
	if (page.status === 'exhausted') return 'unanswered';
	if (page.status !== 'active' || !deliveries) return undefined;
	// What's waiting has only the round that's going on, and a room all of them. Both have to say the same.
	deliveries = deliveries.filter((d) => d.round === page.round);
	if (!deliveries.length) {
		// Only a page that waits for somebody who's asked in their chat says before its first message when that goes out.
		if (page.round === 0 && page.nextAt && Date.parse(page.nextAt) > now && page.reasons.every(inChat)) return 'asked';
		// The server pauses only after a round that reached nobody, and then says when the next one starts. Without that
		// this round has just begun, because the page became urgent, and the one before it may well have reached someone.
		if (page.round > 0 && page.nextAt) return 'missed';
		const began = page.round > 0 ? page.updatedAt : page.createdAt;
		return now - Date.parse(began) > SETTLED_MS ? 'nobody' : 'sending';
	}
	if (deliveries.some((d) => d.status === 'sent' || d.status === 'acked')) return 'reached';
	// The messages of one step go out together, so one that failed says nothing until the others have been tried.
	const steps = [...Map.groupBy(deliveries, (d) => `${d.round} ${d.step}`).values()];
	const tried = steps.filter((sent) => !sent.some(firstTry));
	if (tried.some((sent) => sent.some((d) => d.status === 'failed' || d.error))) return 'failing';
	return 'sending';
}

/** What a chat asks by itself, with a way to answer. */
const inChat = (reason: Page['reasons'][number]) => reason.kind === 'question' || reason.kind === 'approval';

/** Still on its way for the first time, so there's no telling yet. */
const firstTry = (d: PageDelivery) => (d.status === 'pending' || d.status === 'sending') && d.attempts === 0 && !d.error;

/** What went wrong with the latest message on each kind of channel: "ntfy and Email: could not reach the provider". */
export function failures(deliveries: readonly PageDelivery[]): string[] {
	const latest = new Map<string, string>();
	for (const d of deliveries.toSorted((a, b) => compareTimes(a.createdAt, b.createdAt)))
		if (d.error) latest.set(nameOf('channels', d.channelKind), visible(d.error));
	const same = Map.groupBy(latest, ([, error]) => error);
	return [...same].map(([error, channels]) => `${listed(channels.map(([channel]) => channel))}: ${error}`);
}

/** Refused or unanswered so far, and due to be sent again. One that won't be is `failed`. */
export const retrying = (d: PageDelivery) => d.status === 'pending' && d.attempts > 0;

/** How the messages that went out together ended, for the line about them. Empty when all of them got through. */
export function outcomeOf(deliveries: readonly PageDelivery[]): string {
	const count = (...statuses: PageDelivery['status'][]) => deliveries.filter((d) => statuses.includes(d.status)).length;
	const all = deliveries.length;
	const failed = deliveries.filter((d) => d.status === 'failed');
	const through = count('sent', 'acked');
	const moving = count('pending', 'sending');
	// Someone acknowledged, the incident ended or the next person's turn came, so nothing more is sent. One that
	// was on its way at that moment may have got there.
	const stopped = count('dropped');

	if (failed.length === all) return 'Nothing got through.';
	if (through === all) return '';
	if (stopped === all) return 'It was stopped, and may not have got through.';
	if (moving === all) return deliveries.some(retrying) ? "It hasn't got through yet, and is being sent again." : 'On its way.';

	const bad = failed.length ? `${listed([...new Set(failed.map((d) => nameOf('channels', d.channelKind)))])} failed` : '';
	const rest = all - failed.length;
	if (through === rest) return `${bad}, the rest got through.`;
	if (moving === rest) return `${bad}, the rest is still on its way.`;
	if (stopped === rest) return `${bad}, the rest was stopped.`;
	const parts = [
		bad,
		through && `${through} got through`,
		moving && `${moving} ${moving === 1 ? 'is' : 'are'} still on the way`,
		stopped && `${stopped} ${stopped === 1 ? 'was' : 'were'} stopped`
	];
	const said = parts.flatMap((part) => part || []);
	return `${listed(said, said.length)}.`;
}

export interface ReachNews {
	/** The fact, short enough for a headline. */
	says: string;
	/** Why, and what Firstline does about it by itself. */
	why: string;
	/** What the person who reads it can do. */
	todo: string;
	/** Whether the setup of channels and rotas is what has to change. */
	setup: boolean;
}

/** What to tell whoever is looking about a page that nobody has seen or answered. Undefined when it's in hand. */
export function reachNews(
	page: Page,
	deliveries: readonly PageDelivery[] | undefined,
	now: number,
	about = 'this'
): ReachNews | undefined {
	const round = (deliveries ?? []).filter((d) => d.round === page.round);
	/** Someone may have been told in an earlier round, and then hasn't answered. */
	const again = page.round > 0;
	const untold = {
		says: again ? 'This round of paging reaches nobody.' : 'Nobody has been told.',
		todo: again
			? "Whoever was told before hasn't answered. Take it, or call someone yourself."
			: 'You may be the only person who knows. Take it, or call someone yourself.',
		setup: true
	};
	switch (reachOf(page, deliveries, now)) {
		case 'failing':
			return {
				...untold,
				why: `Every message about ${about} has failed so far${again ? ' in this round' : ''}. ${sentence(failures(round).join('; '))} Firstline keeps trying.`
			};
		case 'nobody':
			return {
				...untold,
				why: `The page about ${about} has nobody to go to, because no one on call has a channel that's on for it.`
			};
		case 'missed':
			return {
				...untold,
				says: 'The last round of paging reached nobody.',
				why: `Either every message about ${about} failed, or no one on call has a channel that's on for it. Firstline tries again ${page.nextAt && Date.parse(page.nextAt) > now ? `at ${clockTime(new Date(page.nextAt))}` : 'soon'}.`
			};
		case 'unanswered': {
			const due = page.endedAt && Date.parse(page.endedAt) + 30 * 60_000;
			const next = due && due > now ? `at ${clockTime(new Date(due))}` : 'soon';
			return {
				says: 'Nobody has answered.',
				why: `The page about ${about} went through the whole escalation, and nobody acknowledged it. Firstline starts again ${next} if it's still open.`,
				todo: 'Take it, or call someone yourself.',
				setup: false
			};
		}
		case 'held':
			return {
				says: 'Nobody has been told yet.',
				why: `The page about ${about} waits${page.nextAt ? ` until ${dateAndTime(page.nextAt, now)}` : ''}, because nobody is in working hours.`,
				todo: "If it can't wait, page someone urgently or take it yourself.",
				setup: false
			};
		default:
			return undefined;
	}
}

const sentence = (text: string) => (!text || /[.!?]$/.test(text) ? text : `${text}.`);
