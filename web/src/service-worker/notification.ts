/** What the server sends with Web Push, as docs/apps.md describes it. Kept apart from the worker so it can be tested. */
export interface Alert {
	title: string;
	body: string;
	/** The incident room. Empty for a test, which is about no incident. */
	url: string;
	/** The signed link that acknowledges. Absent when there's nothing to acknowledge. */
	ackUrl?: string | undefined;
	/** Where to say that it was shown. Absent from an older server. */
	arrivedUrl?: string | undefined;
	urgent?: boolean | undefined;
	/** Nobody has to respond, as with a test. */
	final?: boolean | undefined;
}

interface ActionOptions extends NotificationOptions {
	actions?: { action: string; title: string }[];
	renotify?: boolean;
	vibrate?: number[];
}

/** Safari opens the form that it could show by itself, and hands over the notification instead of the text. */
export function payloadOf({
	data,
	notification: ready
}: {
	data: { text(): string } | null;
	notification?: Notification;
}): string {
	if (!ready) return data?.text() ?? '';
	return JSON.stringify({ notification: { title: ready.title, body: ready.body, data: ready.data as unknown } });
}

/** Says that a page was shown. The server pages the next person sooner when this device usually does and now doesn't. */
export async function reportArrival(address: string | undefined, waits = [0, 2000, 10_000]) {
	if (!address) return;
	for (const wait of waits) {
		if (wait) await new Promise((resolve) => setTimeout(resolve, wait));
		// The console can be open at another address than the one in the page, which says no more than that it worked.
		const answer = await fetch(address, { method: 'POST', mode: 'no-cors' }).catch(() => undefined);
		if (answer && answer.status < 500) return;
	}
}

export function notificationFor(payload: string, home: string): { title: string; options: ActionOptions } {
	const alert = read(payload, home);
	return {
		title: alert.title,
		options: {
			body: alert.body,
			icon: `${home}icon-192.png`,
			badge: `${home}badge-96.png`,
			// Pages about one incident replace each other, and still make a sound each time. A browser refuses to
			// show one that should sound again and has no tag, so there always is one.
			tag: alert.url || home,
			renotify: true,
			requireInteraction: !!alert.urgent,
			...(alert.urgent && { vibrate: [300, 100, 300, 100, 600] }),
			actions: [
				...(alert.ackUrl && !alert.final ? [{ action: 'ack', title: 'Acknowledge' }] : []),
				{ action: 'open', title: 'Open' }
			],
			data: alert
		}
	};
}

function read(payload: string, home: string): Alert {
	try {
		const sent = JSON.parse(payload) as Partial<Alert> & { notification?: Partial<Alert> & { data?: Partial<Alert> } };
		const { title, body } = sent.notification ?? sent;
		const { url, ackUrl, arrivedUrl, urgent, final } = sent.notification?.data ?? sent;
		if (title) return { title, body: body ?? '', url: url || home, ackUrl, arrivedUrl, urgent, final };
	} catch {
		// Not from this version of the server.
	}
	return { title: 'Firstline needs you', body: 'Open the console to see why.', url: home };
}
