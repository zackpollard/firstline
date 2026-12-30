/**
 * Everything the console knows about one provider: its name, its fields and what to tell people about it.
 * The server's registry generates the data, so a new provider needs nothing here. What plugins add comes from the
 * server while the console runs. So call these where Svelte tracks them, and never once for the whole module.
 */
import { shared } from '#lib/data/shared.svelte.ts';
import data from './integrations.json' with { type: 'json' };

export type Family = keyof typeof data;

export interface ProviderField {
	name: string;
	label: string;
	help?: string;
	type: string;
	options?: string[];
	default?: string;
	required: boolean;
	width?: string;
}

/** A text can hold `{{address}}` and the other placeholders that `setupFor` fills in. */
export interface Step {
	/** Markdown, written by the provider and never taken from what it sends. */
	say: string;
	code?: { label: string; text: string };
}

/** One way to connect a provider that has several, with the fields that belong to it. */
export interface Way {
	/** Ends the sentence "Connect it with …". */
	label: string;
	help?: string;
	fields: string[];
	steps?: Step[];
}

export interface Display {
	chat?: { address: string; approval: string; help: string; rooms?: boolean };
	ways?: Way[];
	label?: string;
	spoken?: string;
	icon?: string;
	nameHelp?: string;
	guide?: { steps: Step[]; test: Step; notes?: Step[] };
	credential?: { label: string; fields: ProviderField[] };
	key?: ProviderField;
	place?: { field: string; before?: string; empty?: string }[];
	install?: { before: string; after: string };
	signIn?: {
		help: string;
		key: { secret: string; label: string; help: string };
		account?: { name: string; before: string; after: string };
	};
}

export interface Provider {
	kind: string;
	name: string;
	description: string;
	capabilities: string[];
	fields: ProviderField[];
	display: Display;
	/** Where it comes from. One that's built in has none. */
	plugin?: Plugin;
}

export interface Plugin {
	id: string;
	name: string;
	by: string;
	version: string;
	/** Another one after an update, or after somebody removed it and installed it again. */
	revision?: string;
}

const builtIn: Record<Family, Provider[]> = data;

/** Undefined until the server has said what there is. No plugin can be an engine. */
function added(family: Family): readonly Provider[] | undefined {
	if (family === 'engines') return [];
	const all: Record<typeof family, readonly object[]> | undefined = shared.integrations.data;
	return all?.[family] as readonly Provider[] | undefined;
}

/** In the order people choose from. */
export const providers = (family: Family): readonly Provider[] => [...builtIn[family], ...(added(family) ?? [])];

/** Undefined for one that isn't here, for example because a newer version stored it or its plugin is gone. */
export const providerOf = (family: Family, kind: string): Provider | undefined =>
	builtIn[family].find((p) => p.kind === kind) ?? added(family)?.find((p) => p.kind === kind);

/** Who wrote it, unless it's built in. It goes wherever people choose it or trust it, because a plugin picks its own name. */
export const byline = (provider: Provider | undefined): string | undefined =>
	provider?.plugin && `Plugin by ${provider.plugin.by}`;

/** Whether a provider is from the plugin that settings with these revisions belong to. The two are loaded one by one. */
export const isCurrent = (provider: Provider, installed: Record<string, string> | undefined): boolean =>
	!provider.plugin || installed?.[provider.plugin.id] === provider.plugin.revision;

export const can = (provider: Provider | undefined, capability: string): boolean =>
	provider?.capabilities.includes(capability) ?? false;

/** What to call it, also when nothing else is known about it. */
export function nameOf(family: Family, kind: string): string {
	const provider = providerOf(family, kind);
	return provider?.display.label ?? provider?.name ?? kind;
}

/** The name of an engine in the middle of a sentence. */
export const spoken = (engine: string): string => providerOf('engines', engine)?.display.spoken ?? nameOf('engines', engine);

/** Options for a `Choice`. */
export const choices = (family: Family): { value: string; label: string; help: string }[] =>
	providers(family).map((p) => ({
		...{ value: p.kind, label: p.name },
		help: p.plugin ? `${byline(p)}. ${p.description}` : p.description
	}));

const what: Record<Family, string> = {
	channels: 'kind of channel',
	engines: 'engine',
	importers: 'kind of tool to move from',
	sources: 'kind of source',
	stores: 'kind of secret store',
	targets: 'kind of place to publish to'
};

/** What to say about one that isn't here, or undefined when it is, or when nobody knows yet. */
export function missing(family: Family, kind: string): string | undefined {
	if (providerOf(family, kind)) return undefined;
	// Only what a plugin brings has a dot in its kind.
	if (!kind.includes('.')) return `This version of Firstline has no ${what[family]} called “${kind}”.`;
	return added(family) && `No plugin here has the ${what[family]} “${kind}”.`;
}
