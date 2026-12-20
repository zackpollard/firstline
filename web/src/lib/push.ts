/** Whether this browser can get pages from Firstline itself, and if not, what would help. */
export type PushSupport = 'ready' | 'blocked' | 'install-first' | 'needs-https' | 'unsupported';

export function pushSupport(): PushSupport {
	if (!isSecureContext) return 'needs-https';
	if (!('serviceWorker' in navigator) || !('PushManager' in window) || !('Notification' in window)) {
		// iPhones only offer it to apps on the home screen.
		return /iPhone|iPad/.test(navigator.userAgent) && !matchMedia('(display-mode: standalone)').matches
			? 'install-first'
			: 'unsupported';
	}
	return Notification.permission === 'denied' ? 'blocked' : 'ready';
}

/**
 * Asks for permission and subscribes this browser. The result is the `config` of a `webpush` channel;
 * `key` comes from getWebPushKey. Call it from a click, because browsers ignore the request otherwise.
 * Returns undefined when the person says no.
 */
export async function subscribeToPush(key: string): Promise<PushSubscriptionJSON | undefined> {
	if ((await Notification.requestPermission()) !== 'granted') return undefined;
	const { pushManager } = await navigator.serviceWorker.ready;
	const existing = await pushManager.getSubscription();
	// Other channels may depend on this one, so it's only replaced when the server's key has changed,
	// after which it can't receive anything.
	if (existing && sameKey(existing.options.applicationServerKey, key)) return existing.toJSON();
	await existing?.unsubscribe();
	return (await pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key })).toJSON();
}

function sameKey(used: ArrayBuffer | null, key: string): boolean {
	if (!used) return false;
	const text = btoa(String.fromCharCode(...new Uint8Array(used)));
	return text.replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '') === key.replaceAll('=', '');
}
