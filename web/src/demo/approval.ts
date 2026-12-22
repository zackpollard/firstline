import { toolActions } from '#lib/words.ts';
import type { RoomToolCall, Runner, ToolCall } from './db.ts';

/** The words of domain.ToolCall: what a call would run, and what its caller says about it. The server writes both. */
export function withApproval<C extends ToolCall>(call: C, runners: readonly Runner[]): C {
	if (call.status !== 'pending_approval') return call;
	const runner = runners.find((r) => r.id === call.runnerId)?.name;
	const who = call.actor.kind === 'agent' ? 'The responder' : 'The API client';
	return {
		...call,
		approvalWords: plainWords(call) + (runner ? ` on ${runner}` : ''),
		approvalAction: `${call.tool}${runner ? ` on ${runner}` : ''} (${call.class})\n${argumentLines(call.args)}`,
		...(call.reason && { approvalClaim: `${who}'s claim, not checked: ${call.reason}` })
	};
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
