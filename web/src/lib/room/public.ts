import type { Component, Incident, IncidentComponent } from '#lib/api/index.ts';
import { worse } from './affected.ts';

/** The status outsiders read. They never see "triggered". */
export function publicStatus(status: Incident['status']): Exclude<Incident['status'], 'triggered'> {
	return status === 'triggered' ? 'investigating' : status;
}

/**
 * Where outsiders read about something. The status page may live under a path, which doesn't have to end in a slash.
 * The server doesn't start with a status address that has a query or a fragment, so there's none to keep.
 */
export const onStatusPage = (statusUrl: string, path: string) => `${statusUrl.replace(/\/*$/, '')}/${path}`;

/** What's needed of an incident to title it, so one that doesn't exist yet can be previewed. */
export type Titled = Pick<Incident, 'publicTitle'> & {
	components: readonly (Pick<IncidentComponent, 'componentId' | 'impact'> & Partial<Pick<IncidentComponent, 'worstImpact'>>)[];
};

/**
 * What outsiders see as the title. The server has the same rule in `domain.PublicTitle`: it names what's
 * affected now, and once nothing is, what was.
 */
export function publicTitle(incident: Titled, components: readonly Component[]): string {
	if (incident.publicTitle) return incident.publicTitle;
	for (const now of [true, false]) {
		const named = incident.components.flatMap((part) => {
			const component = components.find((c) => c.id === part.componentId);
			const impact = now ? part.impact : (part.worstImpact ?? 'none');
			return component?.public && impact !== 'none' ? [{ name: component.name, impact }] : [];
		});
		if (!named.length) continue;
		const verb = named.length === 1 ? (now ? 'is' : 'was') : now ? 'are' : 'were';
		const state = named.some((part) => part.impact === 'outage') ? 'unavailable' : 'having problems';
		return `${joinNames(named.map((part) => part.name))} ${verb} ${state}`;
	}
	return 'Service problem';
}

/** The incident as resolving it leaves it: nothing is affected any more, and its title says what was. */
export function onceResolved<I extends Titled>(incident: I): I {
	const components = incident.components.map((part) => ({
		...part,
		impact: 'none' as const,
		worstImpact: worse(part.impact, part.worstImpact ?? 'none')
	}));
	return { ...incident, components };
}

/** "A", "A and B", "A, B and C", "A, B, C and 4 others", as the status page writes it. */
export function joinNames(names: readonly string[]): string {
	if (names.length <= 1) return names[0] ?? '';
	if (names.length <= 4) return `${names.slice(0, -1).join(', ')} and ${names.at(-1)}`;
	return `${names.slice(0, 3).join(', ')} and ${names.length - 3} others`;
}

export interface Private {
	/** Internal components, runners, and the operator's own list. */
	names: readonly string[];
	/** Hosts that outsiders know already, such as the status page's own. */
	allowedHosts?: readonly string[];
}

const address = /(?<![\d.])(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)(?:\/\d{1,2})?(?![\d.])/g;
const host = /\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,24}\b/gi;
const path = /(?:^|[\s("'`])((?:\/(?:etc|var|mnt|home|root|opt|srv|usr|data|proc|sys|run|tmp)\/|[A-Z]:\\)[^\s"')`]*)/g;
const port = /\b(?:localhost|port)\s*:?\s*\d{2,5}\b/i;
const credential =
	/\b(?:passw(?:or)?d|passphrase|secret|token|api[_-]?key)["']?\s*[=:]\s*\S+|\b(?:sk-|gh[opsu]_|xox[abprs]-)[\w-]{12,}/i;

/**
 * Things in a text that outsiders weren't meant to read. The server refuses them from the responder,
 * but lets people write what they like, so for people this is only a warning before they publish.
 */
export function privateDetails(text: string, { names, allowedHosts = [] }: Private): string[] {
	const found: string[] = [];
	const allowed = allowedHosts.map((h) => h.toLowerCase());
	if (credential.test(text)) found.push('something that looks like a password or key');
	for (const [match] of text.matchAll(address)) found.push(`the address ${match}`);
	for (const [match] of text.matchAll(host)) if (!allowed.includes(match.toLowerCase())) found.push(`the host or file ${match}`);
	for (const [, match] of text.matchAll(path)) found.push(`the path ${match}`);
	const listening = port.exec(text)?.[0];
	if (listening) found.push(listening);
	for (const name of names)
		if (name.trim().length > 1 && hasWord(text, name.trim())) found.push(`the internal name ${name.trim()}`);
	return [...new Set(found)];
}

/** Ways to write the same name: home-assistant for Home Assistant, or the apostrophe a phone types. */
const folded = (text: string) =>
	text
		.replace(/[-_\u2010\u2011]/g, ' ')
		.replaceAll('\u2019', "'")
		.trim()
		.split(/\s+/)
		.join(' ')
		.toLowerCase();

/**
 * The first of the words and phrases that must never go public that a text has, or undefined. The server refuses
 * them from everybody, by the same rule: `redact.ForbiddenPhrase`. It also looks at what the formatting leaves.
 */
export function forbiddenPhrase(text: string, phrases: readonly string[]): string | undefined {
	const ways = [folded(text), folded(text.replace(/[*~`\\]/g, ''))];
	return phrases.find((phrase) => folded(phrase) && ways.some((way) => hasWord(way, folded(phrase))))?.trim();
}

function hasWord(text: string, word: string): boolean {
	const escaped = word.replace(/[\\^$.*+?()[\]{}|]/g, '\\$&');
	return new RegExp(`(?<![\\p{L}\\p{N}\\p{M}_])${escaped}(?![\\p{L}\\p{N}\\p{M}_])`, 'iu').test(text);
}
