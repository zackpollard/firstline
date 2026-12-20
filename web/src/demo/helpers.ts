import { Refusal } from './world.ts';

/** What operations share: refusing a field the way the server does, making secrets, and taking a while. */
export const refuse = (field: string, message: string) => new Refusal(422, message, field);

export const secret = (prefix: string) =>
	`${prefix}_${Array.from({ length: 4 }, () => Math.random().toString(36).slice(2, 10)).join('')}`;

export const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

export function free(list: { id: string; slug: string }[], slug: string, except?: string) {
	if (list.some((item) => item.slug === slug && item.id !== except)) throw refuse('slug', 'is already used');
	return slug;
}
