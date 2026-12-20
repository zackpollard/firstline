import { redirect } from '@sveltejs/kit';
import { resolve } from '$app/paths';
import { api, call } from '#lib/api/index.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ fetch }) => {
	const options = await call(api.GET('/api/v1/auth/options', { fetch }));
	if (!options.setupNeeded) redirect(307, resolve('login'));
	return { options };
};
