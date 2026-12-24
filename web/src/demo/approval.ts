import { toolActions } from '#lib/words.ts';
import type { RoomToolCall, Runner, ToolCall } from './db.ts';

/** The words of domain.ToolCall: what a call would run, and what its caller says about it. The server writes both. */
export function withApproval<C extends ToolCall>(given: C, runners: readonly Runner[]): C {
	const call = needsAdmin(given) ? { ...given, adminOnly: true } : given;
	if (call.status !== 'pending_approval') return call;
	const runner = runners.find((r) => r.id === call.runnerId)?.name;
	const who = call.actor.kind === 'agent' ? 'The responder' : 'The API client';
	return {
		...call,
		approvalWords:
			plainWords(call) + (runner ? ` on ${runner}` : '') + (oneTimeKeys(call).length ? ' with a secret for this one run' : ''),
		approvalAction: approvalAction(call, runner),
		...(call.reason && { approvalClaim: `${who}'s claim, not checked: ${call.reason}` })
	};
}

interface Script {
	command: string;
	expected: string;
	seconds: number;
	uid: string;
	_oneTimeKeys?: { variable: string; store: string; key: string; called?: string }[];
}
const oneTimeKeys = ({ tool, args }: Pick<ToolCall, 'tool' | 'args'>) =>
	tool === 'run_command' ? ((args as Script)._oneTimeKeys ?? []) : [];

/** Whether only an admin can approve a call, whatever policy says. */
export const needsAdmin = (call: Pick<ToolCall, 'tool' | 'args'>) =>
	call.tool === 'propose_change' || oneTimeKeys(call).length > 0;

/** What would run, line by line. */
export function approvalAction(call: Pick<ToolCall, 'tool' | 'class' | 'args'>, runner = ''): string {
	const first = `${call.tool}${runner && ` on ${runner}`} (${call.class})`;
	const keys = oneTimeKeys(call);
	if (!keys.length) return `${first}\n${argumentLines(call.args)}`;
	const script = call.args as Script;
	return [
		first,
		`As the runner in /\nUser: ${script.uid}\nTime limit: ${script.seconds} seconds\nRun once with /bin/sh -c`,
		...script.command.split('\n').map((line) => '│ ' + line),
		`For this one run only, the script gets what isn't allowed on ${runner} otherwise:`,
		...keys.map(
			({ variable, store, key, called }) =>
				`${variable} on ${runner} is the key ${JSON.stringify(key)} from the store ${store}` +
				(called ? `, which calls it ${JSON.stringify(called)}` : '')
		),
		'Only an admin can approve that, and the next run has to ask again.',
		"The command can print or send the secret in a form Firstline doesn't recognise.",
		`Expected: ${script.expected}`
	].join('\n');
}

/** What the server's words package makes of a call, near enough for the tools in the demo. */
export function plainWords({ tool, args }: Pick<ToolCall, 'tool' | 'args'>): string {
	const texts = Object.values(args ?? {}).filter((value) => typeof value === 'string');
	const ask = toolActions[tool]?.[0];
	const { container, network } = (args ?? {}) as { container?: string; network?: string };
	if (tool === 'run_command' && container) return `${ask} inside ${container}`;
	if (ask) return ask.replace('{}', texts[0] ?? '').replace('{network}', network ?? '');
	const [server, name] = tool.includes('__') ? tool.split('__') : ['', tool];
	const said = [name!.replace(/[_-]/g, ' '), ...(texts.length === 1 ? texts : [])].join(' ');
	return said.charAt(0).toUpperCase() + said.slice(1) + (server && ` through ${server}`);
}

export function argumentLines(args: unknown): string {
	const entries = Object.entries(typeof args === 'object' && args !== null ? args : {});
	if (!entries.length) return 'No arguments.';
	return entries
		.toSorted(([a], [b]) => (a < b ? -1 : 1))
		.map(([name, value]) => `${name}: ${JSON.stringify(value)}`)
		.join('\n');
}

const PREVIEW = 2000;

/** A call as the incident room has it, with only the beginning of a long output. */
export function roomCall(call: ToolCall): RoomToolCall {
	const characters = [...call.output];
	return characters.length > PREVIEW ? { ...call, output: characters.slice(0, PREVIEW).join(''), outputCut: true } : call;
}
