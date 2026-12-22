import { can, choices, providerOf, providers, type ProviderField } from '#lib/config/catalog.ts';
import type { PublishTarget, Settings } from '#lib/api/index.ts';

export type TargetKind = PublishTarget['kind'];
export type TargetField = Exclude<keyof PublishTarget, 'id' | 'kind' | 'enabled'>;

export const targetKinds = choices<TargetKind>('targets');

/** The settings of a kind, apart from the secret. An unknown one has none that could be shown. */
export const targetFields = (kind: string) =>
	(providerOf('targets', kind)?.fields ?? []).filter((f) => f.name !== 'secretName') as (ProviderField & {
		name: Exclude<TargetField, 'secretName'>;
	})[];

/** What to enter to sign in there, or undefined when it needs nothing. */
export const credentialOf = (kind: string) => {
	const provider = providerOf('targets', kind);
	return can(provider, 'credential') ? provider?.display.credential : undefined;
};

/** Where a target's copy goes, in short. */
export function destination(target: PublishTarget): string {
	const provider = providerOf('targets', target.kind);
	const parts = provider?.display.place ?? [];
	return parts
		.map(({ field, before = '', empty = '' }) => {
			let value = (target[field as TargetField] ?? '').trim();
			if (provider?.fields.find((f) => f.name === field)?.type === 'url') value = /^https?:\/\/([^/]+)/.exec(value)?.[1] ?? '';
			if (before === '/') value = value.replace(/^\//, '');
			return value || empty ? before + (value || empty) : '';
		})
		.join('');
}

/**
 * A target with every field spelled out, and those of another kind emptied. The server writes a new list
 * over the old one, so a field that's left out would keep what the target in the same place had before.
 * One of a kind that this version doesn't have keeps everything it has.
 */
export function targetBody(target: PublishTarget): Required<PublishTarget> {
	const { id, kind, enabled } = target;
	const provider = providerOf('targets', kind);
	const of = (name: TargetField) =>
		!provider || provider.fields.some((field) => field.name === name) ? (target[name] ?? '').trim() : '';
	return {
		...{ id, kind, enabled, path: of('path'), endpoint: of('endpoint'), region: of('region'), bucket: of('bucket') },
		...{ prefix: of('prefix'), repository: of('repository'), branch: of('branch'), secretName: of('secretName') }
	};
}

/**
 * The name to store newly typed keys under. It's always a new one: a secret under a fitting name may be
 * in use elsewhere, and the old keys have to keep working until the target points at the new ones.
 */
export function secretNameFor(id: string, targets: readonly PublishTarget[], stored: readonly string[]): string {
	const base = `publish_${id.replaceAll('-', '_')}`.slice(0, 60);
	const taken = new Set([...stored, ...targets.map((t) => t.secretName)]);
	let name = base;
	for (let n = 2; taken.has(name); n++) name = `${base}_${n}`;
	return name;
}

/** A credential the way the server reads it from a secret: the value itself, or an object when there are several. */
export function credentialSecret(fields: readonly ProviderField[], typed: Record<string, string>): string {
	const values = fields.map(({ name }) => [name, (typed[name] ?? '').trim()] as const);
	return values.length === 1 ? values[0]![1] : JSON.stringify(Object.fromEntries(values));
}

/** The secrets that engines sign in with. They have a place of their own, so nothing else uses or offers them. */
export const engineSecrets = new Set(providers('engines').flatMap((e) => e.display.signIn?.key.secret ?? []));

/** What each secret is for, by name. Names that are used and not stored are in here too. */
export function secretUses(settings: Settings | undefined): Map<string, string[]> {
	const uses = new Map<string, string[]>([...engineSecrets].map((name) => [name, ['The responder signs in with it']]));
	for (const target of settings?.publish.targets ?? []) {
		if (!target.secretName || (providerOf('targets', target.kind) && !credentialOf(target.kind))) continue;
		uses.set(target.secretName, [...(uses.get(target.secretName) ?? []), `The status page is published to ${target.id} with it`]);
	}
	return uses;
}
