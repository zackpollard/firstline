import type { ToolCall } from './db.ts';
import { Refusal } from './world.ts';

/** What operations share: refusing a field the way the server does, making secrets, and taking a while. */
export const refuse = (field: string, message: string) => new Refusal(422, message, field);

export const secret = (prefix: string) =>
	`${prefix}_${Array.from({ length: 4 }, () => Math.random().toString(36).slice(2, 10)).join('')}`;

/** In lowercase hex, as the server writes the versions of lists and the endpoints of browsers. */
export async function sha256(text: string): Promise<string> {
	const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text));
	return [...new Uint8Array(hash)].map((byte) => byte.toString(16).padStart(2, '0')).join('');
}

/** Whether a call ran, as Firstline notes it when the call gets this status. A failed one may say otherwise. */
export const ranOf = (status: ToolCall['status']): ToolCall['ran'] =>
	status === 'running' ? 'unknown' : status === 'succeeded' || status === 'failed' ? 'yes' : 'no';

export const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

export function free(list: { id: string; slug: string }[], slug: string, except?: string) {
	if (list.some((item) => item.slug === slug && item.id !== except)) throw refuse('slug', 'is already used');
	return slug;
}
