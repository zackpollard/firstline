import { redirect } from '@sveltejs/kit';
import { resolve } from '$app/paths';
import { api, call } from '#lib/api/index.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ fetch }) => {
	const { setupNeeded } = await call(api.GET('/api/v1/auth/options', { fetch }));
	if (!setupNeeded) redirect(307, resolve('login'));
};
