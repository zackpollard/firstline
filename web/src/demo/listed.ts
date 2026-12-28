import type { Runner, ToolSpec } from './db.ts';

/** A runner's own patterns mind the case, unlike those of a rule. The demo only has stars in them. */
const fits = (list: readonly string[] = [], value: string) =>
	list.some((pattern) =>
		new RegExp(`^${pattern.replace(/[\^$\\.+?()[\]{}|]/g, '\\$&').replaceAll('*', '[^/]*')}$`, 's').test(value)
	);

/** Who's asked about these doesn't depend on what the host's file lists. */
const commands = ['run_command', 'docker_network_connect'];

/**
 * Why a person has to be asked about something that the host's file doesn't list, in the server's words. Undefined
 * for what's listed, and on a host that doesn't let anybody ask. It knows the tools and lists that the demo has.
 */
export function unlisted(
	{ name, class: kind }: Pick<ToolSpec, 'name' | 'class'>,
	args: Record<string, unknown>,
	runner: Pick<Runner, 'name' | 'tools'> | undefined
): string | undefined {
	const lists = runner?.tools.find((tool) => tool.name === 'ask_for_the_rest')?.lists;
	if (!lists || commands.includes(name) || !runner.tools.some((tool) => tool.name === name) || name.startsWith('script_')) return;
	const acts = kind !== 'read' && kind !== 'platform';
	if (acts && !fits(lists.tools, name))
		return `${name} isn't switched on for ${runner.name}, so a person has to approve each use.`;

	const given = (arg: string) => (typeof args[arg] === 'string' ? args[arg] : '');
	const [container, unit, path, address] = [given('container'), given('unit'), clean(given('path')), addressOf(given('url'))];
	const what =
		(container && !fits(lists.containers, container) && container) ||
		(unit && !(name === 'journal' && unit === 'boots') && !fits(lists.units, unit.replace(/\.service$/, '')) && unit) ||
		(path && !lists.paths?.some((dir) => `${path}/`.startsWith(`${dir}/`)) && path) ||
		(address && !fits(lists.network, address) && address);
	if (!what) return;
	const how = acts ? 'approve this' : name === 'http_check' ? 'approve checking it' : 'approve reading it';
	return `${what} isn't on this host's list, so a person has to ${how}.`;
}

/** A path as the server reads it, without dots and double slashes. */
const clean = (path: string) =>
	path &&
	decodeURI(new URL(encodeURI(path), 'file:').pathname)
		.replace(/\/{2,}/g, '/')
		.replace(/(.)\/$/, '$1');

/** The host and port that an address reaches. */
function addressOf(url: string): string {
	try {
		const { hostname, port, protocol } = new URL(url);
		return `${hostname}:${port || (protocol === 'https:' ? 443 : 80)}`;
	} catch {
		return ''; // The runner says what's wrong with it.
	}
}
