import { redirect } from '@sveltejs/kit';
import { resolve } from '$app/paths';
import { api, call } from '#lib/api/index.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ fetch, url }) => {
	const options = await call(api.GET('/api/v1/auth/options', { fetch }));
	// Setup is needed while no admin can sign in, and others may be able to all the same. They come here from
	// the setup page, and so does anyone whom single sign-on sent back with a problem, or who has to sign in again.
	const meant = ['error', 'existing', 'again'].some((name) => url.searchParams.has(name));
	if (options.setupNeeded && !meant) redirect(307, resolve('setup'));
	return { options };
};
