/**
 * What the server sends with Web Push, as JSON: `Message` in internal/paging/channels. Kept apart from the
 * worker so it can be tested.
 */
export interface Alert {
	title: string;
	body: string;
	/** The incident room. Empty for a test, which is about no incident. */
	url: string;
	/** The signed link that acknowledges. Absent when there's nothing to acknowledge. */
	ackUrl?: string | undefined;
	urgent?: boolean | undefined;
	/** Nobody has to respond, as with a test. */
	final?: boolean | undefined;
}

interface ActionOptions extends NotificationOptions {
	actions?: { action: string; title: string }[];
	renotify?: boolean;
	vibrate?: number[];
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
		const { title, body, url, ackUrl, urgent, final } = JSON.parse(payload) as Partial<Alert>;
		if (title) return { title, body: body ?? '', url: url || home, ackUrl, urgent, final };
	} catch {
		// Not from this version of the server.
	}
	return { title: 'Firstline needs you', body: 'Open the console to see why.', url: home };
}
