/** What the server sends with Web Push, as JSON. Kept apart from the worker so it can be tested. */
export interface Alert {
	title: string;
	body: string;
	/** The incident room. */
	url: string;
	/** The signed link that acknowledges. Absent for tests and messages that need no answer. */
	ackUrl?: string | undefined;
	urgent?: boolean | undefined;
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
			// Pages about one incident replace each other, and still make a sound each time.
			tag: alert.url,
			renotify: true,
			requireInteraction: !!alert.urgent,
			...(alert.urgent && { vibrate: [300, 100, 300, 100, 600] }),
			actions: [...(alert.ackUrl ? [{ action: 'ack', title: 'Acknowledge' }] : []), { action: 'open', title: 'Open' }],
			data: alert
		}
	};
}

function read(payload: string, home: string): Alert {
	try {
		const { title, body, url, ackUrl, urgent } = JSON.parse(payload) as Partial<Alert>;
		if (title) return { title, body: body ?? '', url: url ?? home, ackUrl, urgent };
	} catch {
		// Not from this version of the server.
	}
	return { title: 'Firstline needs you', body: 'Open the console to see why.', url: home };
}
