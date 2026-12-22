import type { Source } from '#lib/api/index.ts';
import { can, choices, providerOf, type Display, type Step } from './catalog.ts';
import { exampleMessage, mappingOf } from './webhook.ts';

export type SourceKind = Exclude<Source['kind'], 'builtin'>;

export const sourceKinds = choices<SourceKind>('sources');

/** Stands in for an address the server no longer knows. */
export const NO_ADDRESS = 'YOUR-ADDRESS';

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

/** How a job tells a heartbeat that it's alive. */
export function heartbeatSetup(address: string = NO_ADDRESS): Step[] {
	const url = shellQuoted(address);
	return [
		{
			say: 'Call this address when the job has finished. Any kind of request will do.',
			code: { label: 'Address', text: address }
		},
		{
			say: 'In a crontab, add it after the command. It only runs when the command worked.',
			code: { label: 'Crontab', text: `30 2 * * * /usr/local/bin/backup && curl -fsS -m 10 --retry 5 -o /dev/null ${url}` }
		},
		{
			say: "In a script, you can also say that it failed, so you hear at once instead of when it's overdue.",
			code: {
				label: 'Script',
				text: `if /usr/local/bin/backup; then\n  curl -fsS -m 10 --retry 5 -o /dev/null ${url}\nelse\n  curl -fsS -m 10 --retry 5 -o /dev/null ${shellQuoted(`${address}/fail`)}\nfi`
			}
		}
	];
}

/** What a person would call a new source of this kind. One that takes anything has no usual name. */
export function usualName(kind: string): string {
	const provider = providerOf('sources', kind);
	return can(provider, 'mapping') ? '' : (provider?.name ?? '');
}
