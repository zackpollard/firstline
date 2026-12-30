import createClient from 'openapi-fetch';
import { ApiError, Unsigned } from './error.ts';
import type { ErrorModel, PasskeyAsk, paths } from './schema.d.ts';

let onSignedOut = () => {};
let session = 0;
const issuedIn = new WeakMap<Request, number>();

/** Starts over after signing in or out, so a late answer to an older session's request can't end the new one. */
export function newSession() {
	session += 1;
}

/**
 * For work that goes on for a while, such as a save that waits for another. What it returns says whether the person it
 * began for is still signed in. If not, the rest must not be done in the name of whoever signs in next.
 */
export function sameSession(): () => boolean {
	const begun = session;
	return () => begun === session;
}

export const signedOutFirst = () => new ApiError(401, 'You signed out before this was saved.');

/** Registers what happens when the session has ended. Only the session module uses this. */
export function whenSignedOut(handler: () => void) {
	onSignedOut = handler;
}

/** Has somebody's passkey sign what the server asks for, and returns it for the header. Throws an Unsigned if it doesn't. */
type Agree = (ask: PasskeyAsk, shown?: string) => Promise<string>;
let agree: Agree = () => Promise.reject(new Unsigned('This needs your passkey.'));

/** Registers who asks for a passkey. Only the signing module uses this. */
export function whenAsked(handler: Agree) {
	agree = handler;
}

/**
 * Sends a request, and once more with what a passkey signed if the server wants that. For a page that already shows
 * what would run, `shown` is that text: it's signed right away if it's still the same.
 *
 *     api.POST('/api/v1/toolcalls/{id}/decide', { …, fetch: signing(call.approvalAction) })
 */
export const signing = (shown?: string) => async (request: Request) => {
	const again = request.method === 'GET' ? undefined : request.clone();
	const here = sameSession();
	let response = await fetch(request);
	for (let sent = false; again && response.status === 403; sent = true) {
		const ask = (
			(await response
				.clone()
				.json()
				.catch(() => undefined)) as ErrorModel | undefined
		)?.passkey;
		if (!ask) break;
		if (sent && !ask.why)
			throw new Unsigned(
				'Something between this browser and Firstline removes the Firstline-Passkey header. Let it through the proxy.'
			);
		const answer = await agree(ask, shown);
		if (!here()) throw signedOutFirst();
		const signed = again.clone();
		signed.headers.set('Firstline-Passkey', answer);
		response = await fetch(signed);
	}
	return response;
};

/** The typed API client. Wrap requests in `call`, which throws an ApiError when they fail. */
export const api = createClient<paths>({
	baseUrl: location.origin,
	fetch: signing()
});

api.use({
	onRequest({ request }) {
		issuedIn.set(request, session);
		return undefined;
	},
	async onResponse({ request, response }) {
		if (response.ok) return undefined;
		const signingIn = new URL(request.url).pathname.startsWith('/api/v1/auth/');
		if (response.status === 401 && !signingIn && issuedIn.get(request) === session) onSignedOut();
		throw await ApiError.from(response);
	},
	onError({ error, request }) {
		if (request.signal.aborted) return undefined;
		return error instanceof ApiError ? error : ApiError.unreachable(error);
	}
});

/**
 * Waits for a request and returns its body.
 *
 *     const incident = await call(api.GET('/api/v1/incidents/{id}', { params: { path: { id } } }));
 */
export async function call<T>(request: Promise<{ data?: T; response: Response }>): Promise<T> {
	const { data } = await request;
	return data as T; // Failures were thrown above; 204 replies have no body and T is undefined.
}

/** A list that's saved as a whole, with the version it has on the server. */
export interface Versioned<T> {
	list: T;
	/** Empty when a proxy took it out of the answer. Then `ifMatch` refuses. */
	version: string;
}

/**
 * Like `call`, for the rule lists, which have a version. Send that back with `ifMatch` when saving, and the server
 * refuses with a 409 if someone else has saved since.
 */
export async function versioned<T>(request: Promise<{ data?: T; response: Response }>): Promise<Versioned<T>> {
	const { data, response } = await request;
	return { list: data as T, version: versionOf(response) };
}

/** The version of what's in an answer. Empty when a proxy took it out. */
export function versionOf(response: Response): string {
	const tag = response.headers.get('ETag') ?? '';
	// A proxy that compresses the answer marks the tag as weak or adds a suffix to it. Only the hash in it counts.
	return /[0-9a-f]{64}/.exec(tag)?.[0] ?? tag;
}

/** The header that makes the server refuse a save when someone else has saved since. Throws without a version. */
export function ifMatch(version: string) {
	if (!version)
		throw new ApiError(
			0,
			"Something between this browser and Firstline removes the ETag header, so there's no telling whether someone else has changed this. Let that header through the proxy to save it here."
		);
	return { 'If-Match': `"${version}"` };
}
