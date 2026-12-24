/**
 * Everything the console knows about one provider: its name, its fields and what to tell people about it.
 * The server's registry generates the data, so a new provider needs nothing here.
 */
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
}

const catalog: Record<Family, Provider[]> = data;

/** In the order people choose from. */
export const providers = (family: Family): readonly Provider[] => catalog[family];

/** Undefined for one that this version doesn't have, for example because a newer one stored it. */
export const providerOf = (family: Family, kind: string): Provider | undefined => catalog[family].find((p) => p.kind === kind);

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
export const choices = <K extends string>(family: Family): { value: K; label: string; help: string }[] =>
	catalog[family].map((p) => ({ value: p.kind as K, label: p.name, help: p.description }));

const what: Record<Family, string> = {
	channels: 'kind of channel',
	engines: 'engine',
	importers: 'kind of tool to move from',
	sources: 'kind of source',
	stores: 'kind of secret store',
	targets: 'kind of place to publish to'
};

/** What to say about one that this version doesn't have, or undefined when it does. */
export const missing = (family: Family, kind: string): string | undefined =>
	providerOf(family, kind) ? undefined : `This version of Firstline has no ${what[family]} called “${kind}”.`;
