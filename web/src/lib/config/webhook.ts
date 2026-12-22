import type { Check } from '#lib/api/index.ts';
import { can, providers, type ProviderField } from './catalog.ts';

/** How a generic webhook's JSON is read. The same fields as the server's `config` for such a source. */
export interface Mapping {
	key: string;
	name: string;
	state: string;
	summary: string;
	url: string;
	time: string;
	labels: string;
	arrayPath: string;
	firing: string[];
	ok: string[];
}

/** The settings of a source that reads any JSON, with their names for people and their defaults. */
export const mappingFields: readonly ProviderField[] = providers('sources').find((p) => can(p, 'mapping'))?.fields ?? [];

export const usualMapping = Object.fromEntries(
	mappingFields.map(({ name, type, default: usual = '' }) => [name, type === 'strings' ? usual.split(',') : usual])
) as unknown as Mapping;

/** The mapping a source has, with what it left out filled in. */
export function mappingOf(config: unknown): Mapping {
	const set = typeof config === 'object' && config !== null ? (config as Partial<Mapping>) : {};
	return { ...usualMapping, ...set };
}

/** Only what differs from the usual mapping, which is all the server needs. */
export function mappingConfig(mapping: Mapping): Partial<Mapping> {
	return Object.fromEntries(
		Object.entries(mapping).filter(([name, value]) => String(value) !== String(usualMapping[name as keyof Mapping]))
	);
}

/** One message that this mapping reads, to try it with. */
export function exampleMessage(mapping: Mapping): object {
	const entry = {};
	const put = (path: string, value: unknown) => {
		if (!path) return;
		const steps = path.split('.');
		let at = entry as Record<string, unknown>;
		for (const step of steps.slice(0, -1)) {
			const next = at[step];
			at = (typeof next === 'object' && next !== null ? next : (at[step] = {})) as Record<string, unknown>;
		}
		at[steps.at(-1)!] = value;
	};
	put(mapping.key, 'garage-freezer');
	put(mapping.name, 'Garage freezer');
	put(mapping.state, mapping.firing[0] ?? 'firing');
	put(mapping.summary, '-4 °C, and it should be below -15');
	if (!mapping.arrayPath) return entry;
	return mapping.arrayPath.split('.').reduceRight<unknown>((inner, step) => ({ [step]: inner }), [entry]) as object;
}

export interface Heard {
	key: string;
	name: string;
	state: Check['state'];
	summary: string;
	url: string;
	labels: Record<string, string>;
}

/**
 * Reads a message the way the server would, so a mapping can be tried before anything is sent.
 * Returns what it found, or what's wrong in a sentence.
 */
export function readMessage(mapping: Mapping, text: string): { heard: Heard[] } | { problem: string } {
	let root: unknown;
	try {
		root = JSON.parse(text);
	} catch {
		return { problem: "This isn't valid JSON." };
	}
	const entries = mapping.arrayPath ? look(root, mapping.arrayPath) : [root];
	if (!Array.isArray(entries)) return { problem: `There's no list at “${mapping.arrayPath}”.` };
	const heard: Heard[] = [];
	for (const entry of entries) {
		const field = (path: string) => scalar(look(entry, path));
		const key = field(mapping.key);
		if (!key) return { problem: `There's no text or number at “${mapping.key}”, which has to say which check this is.` };
		const said = field(mapping.state);
		const is = (list: string[]) => list.some((word) => word.toLowerCase() === said.toLowerCase());
		const state = is(mapping.firing) ? 'firing' : is(mapping.ok) ? 'ok' : undefined;
		if (!state) {
			return {
				problem: said
					? `“${said}” at “${mapping.state}” is neither a word for trouble nor one for fine.`
					: `There's nothing at “${mapping.state}”, which has to say whether it's fine.`
			};
		}
		const labels = look(entry, mapping.labels);
		if (labels !== undefined && labels !== null && (typeof labels !== 'object' || Array.isArray(labels)))
			return { problem: `What's at “${mapping.labels}” has to be names with values.` };
		heard.push({
			key,
			name: field(mapping.name) || key,
			state,
			summary: field(mapping.summary),
			url: field(mapping.url),
			labels: Object.fromEntries(Object.entries(labels ?? {}).map(([name, value]) => [name, scalar(value)]))
		});
	}
	return { heard };
}

function look(value: unknown, path: string): unknown {
	let at = value;
	for (const step of path.split('.')) {
		if (typeof at !== 'object' || at === null || Array.isArray(at) || !Object.hasOwn(at, step)) return undefined;
		at = (at as Record<string, unknown>)[step];
	}
	return at;
}

const scalar = (value: unknown) => (['string', 'number', 'boolean'].includes(typeof value) ? String(value) : '');
