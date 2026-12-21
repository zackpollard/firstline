import { api, ApiError, call, type Memory } from '#lib/api/index.ts';

type Status = 'retired' | 'unconfirmed';

export async function loadMemories(signal: AbortSignal, status?: Status): Promise<Memory[]> {
	for (let left = 3; ; left--) {
		try {
			return await everyPage(signal, status);
		} catch (error) {
			// The last one of a page was deleted before the next page was asked for.
			if (!left || !(error instanceof ApiError && error.status === 409)) throw error;
		}
	}
}

async function everyPage(signal: AbortSignal, status?: Status): Promise<Memory[]> {
	const result = new Map<string, Memory>(); // One that someone confirms meanwhile can be on two pages.
	let before: string | undefined;
	for (;;) {
		const batch: Memory[] = await call(
			api.GET('/api/v1/memories', {
				signal,
				params: { query: { limit: 200, ...(status && { status }), ...(before && { before }) } }
			})
		);
		for (const m of batch) result.set(m.id, m);
		before = batch.at(-1)?.id;
		if (batch.length < 200) return [...result.values()];
	}
}
