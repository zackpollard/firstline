import { redirect } from '@sveltejs/kit';
import { resolve } from '$app/paths';
import { api, ApiError, call } from '#lib/api/index.ts';
import { loginPath, session } from '#lib/session.svelte.ts';
import type { LayoutLoad } from './$types';

/** Every page in here can rely on someone being signed in. */
export const load: LayoutLoad = async ({ url, fetch, untrack }) => {
	try {
		await session.load(fetch);
	} catch (problem) {
		if (!(problem instanceof ApiError)) throw problem;
		if (problem.status !== 401) return { unreachable: problem };
		const { setupNeeded } = await call(api.GET('/api/v1/auth/options', { fetch }));
		redirect(307, setupNeeded ? resolve('setup') : untrack(() => loginPath(url)));
	}
	return { unreachable: undefined };
};
