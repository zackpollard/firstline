import createClient from 'openapi-fetch';
import { ApiError } from './error.ts';
import type { paths } from './schema.d.ts';

let onSignedOut = () => {};
let session = 0;
const issuedIn = new WeakMap<Request, number>();

/** Starts over after signing in or out, so a late answer to an older session's request can't end the new one. */
export function newSession() {
	session += 1;
}

/** Registers what happens when the session has ended. Only the session module uses this. */
export function whenSignedOut(handler: () => void) {
	onSignedOut = handler;
}

/** The typed API client. Wrap requests in `call`, which throws an ApiError when they fail. */
export const api = createClient<paths>({
	baseUrl: location.origin,
	// Looked up on every call, so tests can replace it.
	fetch: (request) => fetch(request)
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
