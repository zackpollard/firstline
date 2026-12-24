import { version } from '$app/env';
import { assets, immutable } from '$app/manifest';
import { resolve } from '$app/paths';
import { self } from '$app/service-worker';
import { acknowledge, answerFor } from './acknowledge.ts';
import { read, reportArrival, show, type Alert } from './notification.ts';

/**
 * Two jobs: show pages that arrive by Web Push, and open the console when the server can't be
 * reached, so a phone shows what's going on instead of the browser's error page. It never touches the
 * API: an old answer about an incident is worse than none.
 */
const CACHE = `firstline-${version}`;
const shell = resolve('');
const files = new Set([...immutable, ...assets].map(({ path }) => new URL(path, self.registration.scope).pathname));

self.addEventListener('install', (event) => {
	event.waitUntil(
		(async () => {
			const cache = await caches.open(CACHE);
			await cache.addAll([shell, ...files]);
			await self.skipWaiting();
		})()
	);
});

self.addEventListener('activate', (event) => {
	event.waitUntil(
		(async () => {
			for (const name of await caches.keys()) if (name.startsWith('firstline-') && name !== CACHE) await caches.delete(name);
			await self.clients.claim();
		})()
	);
});

self.addEventListener('fetch', (event) => {
	const { request } = event;
	const url = new URL(request.url);
	if (request.method !== 'GET' || url.origin !== location.origin) return;

	if (files.has(url.pathname)) {
		// These names change with their content, so whatever else a proxy says they vary by doesn't matter.
		event.respondWith(caches.match(request, { cacheName: CACHE, ignoreVary: true }).then((hit) => hit ?? fetch(request)));
	} else if (request.mode === 'navigate' && url.pathname.startsWith(shell)) {
		event.respondWith(
			fetch(request).catch(async (problem: unknown) => {
				const saved = await caches.match(shell, { cacheName: CACHE, ignoreVary: true });
				if (saved) return saved;
				throw problem;
			})
		);
	}
});

self.addEventListener('push', (event) => {
	// Browsers drop the subscription of a site that takes a push without showing anything, so an
	// unreadable one still shows up.
	const alert = read(event, shell);
	const { title, options } = show(alert, shell);
	event.waitUntil(self.registration.showNotification(title, options).then(() => reportArrival(alert.arrivedUrl)));
});

self.addEventListener('notificationclick', (event) => {
	const alert = event.notification.data as Alert;
	event.notification.close();
	event.waitUntil(event.action === 'ack' && alert.ackUrl ? answer(alert, alert.ackUrl) : openConsole(alert.url));
});

/** Acknowledges on the spot, also while the phone is locked, and says how that went. */
async function answer(alert: Alert, link: string) {
	const outcome = await acknowledge(link);
	const { title, options } = answerFor(alert, outcome, shell);
	await self.registration.showNotification(title, options);
	if (outcome.does === 'acknowledged' || outcome.does === 'ended') return;
	// The page behind the link says what's wrong and has the button too. A browser may find that the press
	// was too long ago to open a window. Then there's the notification.
	await self.clients.openWindow(link).catch(() => null);
}

/** Reuses a window that's already open, because a phone shouldn't collect one for every page. */
async function openConsole(address: string) {
	const url = new URL(address, location.origin);
	if (url.origin !== location.origin) return self.clients.openWindow(url);
	for (const client of await self.clients.matchAll({ type: 'window' })) {
		if (!new URL(client.url).pathname.startsWith(shell)) continue;
		const window = await client.focus();
		return window.navigate(url);
	}
	return self.clients.openWindow(url);
}
