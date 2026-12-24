import { version } from '$app/env';
import { assets, immutable } from '$app/manifest';
import { resolve } from '$app/paths';
import { self } from '$app/service-worker';
import { notificationFor, payloadOf, reportArrival, type Alert } from './notification.ts';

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
	const { title, options } = notificationFor(payloadOf(event), shell);
	event.waitUntil(
		self.registration.showNotification(title, options).then(() => reportArrival((options.data as Alert).arrivedUrl))
	);
});

self.addEventListener('notificationclick', (event) => {
	const alert = event.notification.data as Alert;
	event.notification.close();
	// The link shows a button, and pressing that acknowledges. The link alone proves nothing.
	event.waitUntil(event.action === 'ack' && alert.ackUrl ? self.clients.openWindow(alert.ackUrl) : openConsole(alert.url));
});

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
