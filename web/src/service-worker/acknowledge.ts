import { show, type Alert, type Shown } from './notification.ts';

/** How long to try. A press may only open a window for ten seconds in Chrome, and that's what's left if this fails. */
const PATIENCE = 7_000;

/** What became of a press, in the words of docs/apps.md. “Again” means that nothing from Firstline came in time. */
export interface Outcome {
	does: 'acknowledged' | 'ended' | 'show' | 'again';
	/** What the server says about it, or who acknowledged. */
	text?: string;
}

/** Acknowledges a page through its signed link. */
export async function acknowledge(link: string): Promise<Outcome> {
	const signal = AbortSignal.timeout(PATIENCE);
	for (;;) {
		const outcome = await press(link, signal);
		if (outcome.does !== 'again' || signal.aborted) return outcome;
		await new Promise((resolve) => setTimeout(resolve, 1_000));
	}
}

async function press(link: string, signal: AbortSignal): Promise<Outcome> {
	try {
		// A redirect leads to somebody's sign-in page, which would look like success.
		const answer = await fetch(link, { method: 'POST', headers: { Accept: 'application/json' }, redirect: 'manual', signal });
		const said = (await answer.json()) as { status?: string; by?: string; error?: string; message?: string };
		if (answer.ok) return said.status === 'acknowledged' ? { does: 'acknowledged', text: said.by } : { does: 'again' };
		if (said.error && said.message) {
			if (said.error === 'ended') return { does: 'ended', text: said.message };
			if (answer.status < 500 && answer.status !== 429) return { does: 'show', text: said.message };
		}
	} catch {
		// A phone that just woke may not be online yet, and a proxy says in HTML that Firstline is away.
	}
	return { does: 'again' };
}

/** What takes the place of a notification whose “Acknowledge” was pressed. */
export function answerFor(alert: Alert, { does, text }: Outcome, home: string): Shown {
	if (does === 'show' || does === 'again') {
		// It stays, makes its sound and has its buttons again, because somebody believes that it's done.
		const why = text ?? "Firstline can't be reached, and goes on paging.";
		return show({ ...alert, title: 'Not acknowledged', body: `${alert.title}\n${why}`, loud: true }, home);
	}
	const over =
		does === 'ended'
			? { title: alert.title, body: text! }
			: { title: text ? `Acknowledged by ${text}` : 'Acknowledged', body: alert.title };
	const { title, options } = show({ ...over, url: alert.url, loud: false }, home);
	// A newer page about the same incident can be there already, and has to stay.
	const tag = does === 'ended' ? `${alert.url} over` : options.tag;
	return { title, options: { ...options, tag, silent: true, renotify: false } };
}
