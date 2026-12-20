/*
 * Which channel belongs to this browser. The API can't say, so the browser remembers it together with
 * the address it was set up with; after that changes, the channel no longer reaches this device.
 */
const KEY = 'firstline-push-channel';

export async function subscription(): Promise<PushSubscription | null> {
	const worker = await navigator.serviceWorker.getRegistration();
	return (await worker?.pushManager.getSubscription()) ?? null;
}

export function remember(channelId: string, endpoint: string | undefined) {
	try {
		localStorage.setItem(KEY, JSON.stringify({ channelId, endpoint }));
	} catch {
		// Full, or switched off. The channel works all the same; the page only can't point it out next time.
	}
}

/** The ID of this device's channel, if its subscription still is the one the channel was made with. */
export async function channelHere(): Promise<string | undefined> {
	try {
		const current = (await subscription())?.toJSON().endpoint;
		if (!current) return undefined;
		const { channelId, endpoint } = JSON.parse(localStorage.getItem(KEY) ?? '{}') as { channelId?: string; endpoint?: string };
		return endpoint === current ? channelId : undefined;
	} catch {
		return undefined;
	}
}
