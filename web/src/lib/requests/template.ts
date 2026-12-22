import type { Request as NamedRequest } from '#lib/api/index.ts';
import { invalid } from '#lib/ui/index.ts';

/** How a header's value is made: from a secret, alone or with something before it, or from text. */
export type Way = 'Bearer' | 'Basic' | 'alone' | 'after' | 'text';

export interface HeaderDraft {
	name: string;
	way: Way;
	secret: string;
	/** What goes before the secret, or the whole value. */
	text: string;
}

export function readHeader(name: string, value: string): HeaderDraft {
	const [, before, secret] = /^([^{}]*)\{\{secret\.([\w.-]+)\}\}$/.exec(value) ?? [];
	if (before === undefined || secret === undefined) return { name, way: 'text', secret: '', text: value };
	if (before === '') return { name, way: 'alone', secret, text: '' };
	if (before === 'Bearer ' || before === 'Basic ')
		return { name, way: before === 'Bearer ' ? 'Bearer' : 'Basic', secret, text: '' };
	return { name, way: 'after', secret, text: before };
}

/** The ways a header can be made. One that signs in never holds typed text, so nobody pastes a key there. */
export function waysOf(header: HeaderDraft): Way[] {
	const signsIn = /^(authorization|proxy-authorization|cookie|x-api-key)$/i.test(header.name);
	return [
		...(['Bearer', 'Basic', 'alone', 'after'] as const),
		...(!signsIn || secretsIn(header.text).size ? ['text' as const] : [])
	];
}

/** The way that counts now. A new name can rule out the chosen one. */
export const wayOf = (header: HeaderDraft): Way => (waysOf(header).includes(header.way) ? header.way : 'Bearer');

export function wayInWords(way: Way, secret: string): string {
	const what = secret || 'a secret';
	return {
		Bearer: `Bearer, then ${what}`,
		Basic: `Basic, then ${what}`,
		alone: secret ? `${secret} alone` : 'A secret alone',
		after: `Other text, then ${what}`,
		text: 'Text'
	}[way];
}

export function writeHeader(header: HeaderDraft): string {
	const way = wayOf(header);
	if (way === 'text') return header.text;
	if (!header.secret) throw invalid('headers', `Pick a secret for the header ${header.name}.`);
	const before = { Bearer: 'Bearer ', Basic: 'Basic ', alone: '', after: header.text }[way];
	return `${before}{{secret.${header.secret}}}`;
}

/** The secrets that a request uses. Its body is JSON text, which can spell a name in other ways. */
export const secretsOf = ({ headers, body }: Pick<NamedRequest, 'headers' | 'body'>): Set<string> =>
	secretsIn([headers, body && JSON.parse(body)]);

/** The names of the secrets that a value refers to, however deep inside it they are. */
export function secretsIn(value: unknown): Set<string> {
	return new Set([...JSON.stringify(value ?? '').matchAll(/\{\{\s*secret\.([\w.-]+)\s*\}\}/g)].map((found) => found[1]!));
}
