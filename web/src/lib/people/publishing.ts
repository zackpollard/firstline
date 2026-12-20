import type { PublishTarget, Settings } from '#lib/api/index.ts';

export type TargetKind = PublishTarget['kind'];

export const targetKinds: Record<TargetKind, { label: string; help: string }> = {
	s3: { label: 'S3 storage', help: 'A bucket at Amazon, Cloudflare R2, Backblaze, MinIO or anything else that speaks S3.' },
	github: { label: 'GitHub Pages', help: 'A branch of a repository, which GitHub then serves.' },
	directory: { label: 'A folder', help: 'On the machine Firstline runs on, for a web server or a sync job to pick up.' }
};

/** Where a target's copy goes, in short. */
export function destination(target: PublishTarget): string {
	if (target.kind === 'directory') return target.path || 'No folder set';
	const under = target.prefix ? `/${target.prefix.replace(/^\//, '')}` : '';
	if (target.kind === 'github')
		return `${target.repository || 'No repository set'}${under}, branch ${target.branch || 'gh-pages'}`;
	const host = /^https?:\/\/([^/]+)/.exec(target.endpoint ?? '')?.[1];
	return `${target.bucket || 'No bucket set'}${under}${host ? ` at ${host}` : ''}`;
}

/**
 * A target with every field spelled out, and those of another kind emptied. The server writes a new list
 * over the old one, so a field that's left out would keep what the target in the same place had before.
 */
export function targetBody(target: PublishTarget): Required<PublishTarget> {
	const { id, kind, enabled } = target;
	const of = (name: TargetField) => ((own[kind] as readonly TargetField[]).includes(name) ? (target[name] ?? '').trim() : '');
	return {
		...{ id, kind, enabled, path: of('path'), endpoint: of('endpoint'), region: of('region'), bucket: of('bucket') },
		...{ prefix: of('prefix'), repository: of('repository'), branch: of('branch'), secretName: of('secretName') }
	};
}
type TargetField = Exclude<keyof PublishTarget, 'id' | 'kind' | 'enabled'>;
const own = {
	directory: ['path'],
	s3: ['endpoint', 'region', 'bucket', 'prefix', 'secretName'],
	github: ['repository', 'branch', 'prefix', 'secretName']
} as const;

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

/** An S3 credential, the way the server reads it from a secret. */
export const s3Secret = (accessKey: string, secretKey: string) =>
	JSON.stringify({ accessKey: accessKey.trim(), secretKey: secretKey.trim() });

/** What each secret is for, by name. Names that are used and not stored are in here too. */
export function secretUses(settings: Settings | undefined): Map<string, string[]> {
	const uses = new Map<string, string[]>([['anthropic_api_key', ['The responder signs in with it']]]);
	for (const target of settings?.publish.targets ?? []) {
		if (!target.secretName || target.kind === 'directory') continue;
		uses.set(target.secretName, [...(uses.get(target.secretName) ?? []), `The status page is published to ${target.id} with it`]);
	}
	return uses;
}
