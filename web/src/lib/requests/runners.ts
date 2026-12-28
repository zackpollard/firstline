import type { Runner, ToolSpec } from '#lib/api/index.ts';
import { glob } from '../glob.ts';

/** How named requests get to a host. A runner lists it with its tools, but nobody can use it by itself. */
const sender = 'http_request';
/** This one isn't a tool either. It says that a person can approve whatever the host's file doesn't list. */
const asking = 'ask_for_the_rest';

type Host = Pick<Runner, 'name' | 'online' | 'revokedAt' | 'tools'>;

/** The tools of a host that can be used by name. */
export const toolsOf = (runner: Pick<Runner, 'tools'>) => runner.tools.filter((t) => t.name !== sender && t.name !== asking);

/** Whether the responder can ask for what the host's file doesn't list. Otherwise the host refuses that. */
export const asksForTheRest = (runner: Pick<Runner, 'tools'>) => runner.tools.some((t) => t.name === asking);

/**
 * Whether a tool is only among a host's tools because the responder can ask for the rest there. Its file doesn't
 * switch it on, so a person has to approve each use. Commands always need that, and scripts are in the file.
 */
export function onlyIfApproved(runner: Pick<Runner, 'tools'>, tool: Pick<ToolSpec, 'name' | 'class'>): boolean {
	const entry = runner.tools.find((t) => t.name === asking);
	if (!entry || tool.class === 'read' || tool.class === 'platform') return false;
	if (['run_command', 'docker_network_connect', 'shell'].includes(tool.name) || tool.name.startsWith('script_')) return false;
	return !entry.lists?.tools?.some((pattern) => glob(pattern, tool.name));
}

/** The addresses a host sends requests to. Undefined for a runner from before they could send any. */
export function addressesOf(runner: Pick<Runner, 'tools'>): string[] | undefined {
	const tool = runner.tools.find((t) => t.name === sender);
	return tool && (tool.requests ?? []);
}

/** Why a request to this address can't be sent from this runner now. Undefined when it can. */
export function whyNotFrom(name: string, address: string, secrets: boolean, runners: readonly Host[]): string | undefined {
	const runner = runners.find((r) => r.name === name && !r.revokedAt);
	if (!runner) return `There's no runner named ${name}.`;
	if (!runner.online) return `${name} is offline. This request can't be sent until it's back.`;
	const listed = addressesOf(runner);
	if (!listed) return `The runner on ${name} is too old to send requests. Update it.`;
	const origin = originOf(address);
	if (origin && !listed.includes(origin))
		return `${name} doesn't list ${origin}. Add it under requests in runner.yaml on that host.`;
	if (secrets && !runner.tools.find((t) => t.name === sender)!.commandSecrets)
		return `${name} isn't connected over HTTPS, so it can't be given a secret.`;
}

/** The scheme, host and port, spelled the way a runner lists them. */
function originOf(address: string): string | undefined {
	try {
		const { origin } = new URL(address);
		return origin === 'null' ? undefined : origin;
	} catch {
		return undefined;
	}
}
