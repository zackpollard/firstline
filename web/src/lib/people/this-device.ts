import type { Channel } from '#lib/api/index.ts';

/** What the server keeps of a browser's push address, so that a channel can be told from others without showing it. */
export async function endpointHash(endpoint: string): Promise<string> {
	const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(endpoint));
	return [...new Uint8Array(hash)].map((byte) => byte.toString(16).padStart(2, '0')).join('');
}

/** The same of this browser, if it's subscribed. After its subscription changes, the old channel no longer reaches it. */
export async function thisDevice(): Promise<string | undefined> {
	const worker = await navigator.serviceWorker.getRegistration();
	const endpoint = (await worker?.pushManager.getSubscription())?.endpoint;
	return endpoint ? endpointHash(endpoint) : undefined;
}

/** The channel that belongs to the browser with this address. */
export const channelOf = (channels: readonly Channel[], hash: string | undefined) =>
	hash ? channels.find((channel) => channel.endpointHash === hash) : undefined;
