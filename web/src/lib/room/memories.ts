import type { Message, RoomToolCall } from '#lib/api/index.ts';

/** A brief waits until the engine takes it in, and a turn that fails can leave it unread. */
export function shownMemories(messages: readonly Message[]): string[] {
	return messages.filter((m) => m.kind === 'brief' && m.direction === 'in' && m.deliveredAt).flatMap((m) => m.memoryIds ?? []);
}
export function memoryCall(c: RoomToolCall) {
	return (
		c.actor.kind === 'agent' &&
		c.class === 'platform' &&
		c.status === 'succeeded' &&
		!c.isError &&
		['recall', 'remember', 'update_memory'].includes(c.tool)
	);
}
export function memoryIds(tool: string, output: string): string[] {
	if (tool !== 'recall') {
		const id = /^Saved (mem_[a-zA-Z0-9_-]+) \(/.exec(output)?.[1];
		return id ? [id] : [];
	}
	try {
		const list = JSON.parse(output)?.memories;
		if (Array.isArray(list))
			return list.flatMap((m) => (typeof m?.id === 'string' && /^mem_[a-zA-Z0-9_-]+$/.test(m.id) ? [m.id] : []));
	} catch {
		/* An incomplete answer cannot identify whole memories. */
	}
	return [];
}
