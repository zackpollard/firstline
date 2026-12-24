// Part of the worker, because a browser loads the pictures before it shows anything. With their addresses, a page
// waits for a minute and a half when the phone can't reach the server, for example from outside its network.
import badge from '../../static/badge-96.png?inline';
import icon from '../../static/icon-192.png?inline';

/** What the server sends with Web Push, as docs/apps.md describes it. Kept apart from the worker so it can be tested. */
export interface Alert {
	title: string;
	body: string;
	/** The incident room. The console itself when the message is about no incident, as with a test. */
	url: string;
	/** The signed link that acknowledges. Absent when there's nothing to acknowledge. */
	ackUrl?: string | undefined;
	/** Where to say that it was shown. Absent from an older server. */
	arrivedUrl?: string | undefined;
	/** It has to be heard. Only the server can say that something needn't be. */
	loud: boolean;
}

interface ActionOptions extends NotificationOptions {
	actions?: { action: string; title: string }[];
	renotify?: boolean;
	vibrate?: number[];
}

export interface Shown {
	title: string;
	options: ActionOptions;
}

/** The part of a push event that has the message. */
interface Arrived {
	data: { text(): string } | null;
	/** Safari opens the form that it could show by itself, and hands over this instead of the text. */
	notification?: Notification;
}

export function read({ data, notification }: Arrived, home: string): Alert {
	try {
		const sent = (notification ? { notification } : JSON.parse(data?.text() ?? '')) as Partial<Alert> & {
			notification?: { title?: string; body?: string; data?: Partial<Alert> };
		};
		const { title, body } = sent.notification ?? sent;
		const { url, ackUrl, arrivedUrl, loud } = sent.notification?.data ?? sent;
		if (title) return { title, body: body ?? '', url: url || home, ackUrl, arrivedUrl, loud: loud !== false };
	} catch {
		// Not from this version of the server.
	}
	return { title: 'Firstline needs you', body: 'Open the console to see why.', url: home, loud: true };
}

export function show(alert: Alert): Shown {
	return {
		title: alert.title,
		options: {
			body: alert.body,
			icon,
			badge,
			// Pages about one incident replace each other, and still make a sound each time. A browser refuses to
			// show one that should sound again and has no tag, so there always is one.
			tag: alert.url,
			renotify: true,
			requireInteraction: alert.loud,
			...(alert.loud && { vibrate: [300, 100, 300, 100, 600] }),
			actions: [...(alert.ackUrl ? [{ action: 'ack', title: 'Acknowledge' }] : []), { action: 'open', title: 'Open' }],
			data: alert
		}
	};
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
