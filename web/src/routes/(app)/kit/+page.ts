import { error } from '@sveltejs/kit';
import type { PageLoad } from './$types';

// Only in development. The import has to be inside the condition for builds to leave the kit out.
export const load: PageLoad = async () => {
	if (import.meta.env.DEV) return { Kit: (await import('#demo/kit/Kit.svelte')).default };
	error(404, 'Not found');
};
