import type { MonitorConfig, Source } from '#lib/api/index.ts';
import { can, choices, providerOf, type Display, type Step } from './catalog.ts';
import { exampleMessage, mappingOf } from './webhook.ts';

export type SourceKind = Exclude<Source['kind'], 'builtin'>;

export const sourceKinds = choices<SourceKind>('sources');

/** Stands in for an address the server no longer knows. */
export const NO_ADDRESS = 'YOUR-ADDRESS';
export const NO_KEY = 'YOUR-PING-KEY';

/** Where a job reports with the ping key instead of an address of its own. */
export const pingAddress = (slug: string, key = NO_KEY) => `${location.origin}/ping/${key}/${slug}`;

export type { Step };

export interface Setup {
	steps: Step[];
	/** How to try it, and what to expect then. */
	test: Step;
	/** Worth knowing, but not a step. */
	notes: Step[];
}

/** Quotes text for a shell, so an address can't end the quotes early. */
export const shellQuoted = (text: string) => `'${text.replaceAll("'", `'\\''`)}'`;

/**
 * How a deploy tells Firstline about itself. This console's own address is the right one: the status page
 * may be on another host, or a copy that answers nothing.
 */
export const recordChange = () =>
	[
		`curl ${shellQuoted(`${location.origin}/api/v1/changes`)} \\`,
		'  -H "Authorization: Bearer $TOKEN" \\',
		`  -H 'Content-Type: application/json' \\`,
		`  -d ${shellQuoted(JSON.stringify({ kind: 'deploy', title: 'photos 2.31.0', components: ['photos'], author: 'ci' }))}`
	].join('\n');

/** For a source that says nothing about itself. */
const plain: NonNullable<Display['guide']> = {
	steps: [{ say: 'Send alerts here with an HTTP POST.', code: { label: 'Address', text: '{{address}}' } }],
	test: { say: 'Check that the source shows when it was last heard from.' }
};

/** What to do in the other tool, with the address filled in. */
export function setupFor(kind: string, address: string = NO_ADDRESS, config?: unknown): Setup {
	const provider = providerOf('sources', kind);
	const guide = provider?.display.guide ?? plain;
	const values: Record<string, string> = { address };
	if (can(provider, 'mapping')) {
		const mapping = mappingOf(config);
		values['example'] = JSON.stringify(exampleMessage(mapping));
		for (const [name, value] of Object.entries(mapping))
			values[`config.${name}`] = Array.isArray(value) ? value.map((word) => `\`${word}\``).join(', ') : value;
	}
	const fill = (text: string) =>
		text.replaceAll(/{{([^{}|]+)(?:\|(shell|json))?}}/g, (_, name: string, as?: string) => {
			const value = values[name] ?? '';
			return as === 'shell' ? shellQuoted(value) : as === 'json' ? JSON.stringify(value) : value;
		});
	const filled = ({ say, code }: Step): Step => ({ say: fill(say), ...(code && { code: { ...code, text: fill(code.text) } }) });
	return { steps: guide.steps.map(filled), test: filled(guide.test), notes: (guide.notes ?? []).map(filled) };
}

/** How a job tells a heartbeat how it went. The schedule in its settings is only for the example. */
export function heartbeatSetup(address: string = NO_ADDRESS, config: MonitorConfig = {}): Step[] {
	const url = shellQuoted(address);
	const curl = 'curl -fsS -m 10 --retry 5 -o /dev/null';
	return [
		{
			say: 'Call this address when the job has finished. That counts as a success.',
			code: { label: 'Address', text: address }
		},
		{
			say: 'In a crontab, add it after the command. `$?` is how the command ended, so a failure is reported as well.',
			code: { label: 'Crontab', text: `${config.schedule ?? '30 2 * * *'} /usr/local/bin/backup; ${curl} ${url}/$?` }
		},
		{
			say: `In a script, you can also say when it starts and send what it said. Then you see how long each run took${config.ignoreUnfinished ? '' : ', and hear about one that never finishes'}.`,
			code: {
				label: 'Script',
				text: [
					`url=${url}`,
					`${curl} "$url/start"`,
					'output=$(/usr/local/bin/backup 2>&1)',
					'code=$?',
					`printf '%s' "$output" | tail -c 10000 |\n  ${curl} --data-binary @- "$url/$code"`,
					'exit "$code"'
				].join('\n')
			}
		}
	];
}

/** The rest of what a heartbeat's address can do, after `heartbeatSetup`. */
export const heartbeatWays = ({ ignoreUnfinished }: MonitorConfig) => [
	{
		path: '/start',
		does: ignoreUnfinished ? 'It has started.' : 'It has started. It has to finish within the time that it may be late by.'
	},
	{ path: '/fail', does: 'It failed.' },
	{ path: '/0 to /255', does: 'It ended with this exit code. Anything but 0 is a failure.' },
	{ path: '/log', does: 'Only a note. What it sends is kept, and nothing else changes.' },
	{ path: '?rid=', does: 'A UUID that tells runs apart when they overlap. Use the same one for the start and the end.' }
];

/** What a person would call a new source of this kind. One that takes anything has no usual name. */
export function usualName(kind: string): string {
	const provider = providerOf('sources', kind);
	return can(provider, 'mapping') ? '' : (provider?.name ?? '');
}
