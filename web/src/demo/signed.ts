import { handheld } from '../lib/people/devices.ts';
import { approvalAction, withApproval } from './approval.ts';
import type { Channel, MonitorConfig, PasskeyAsk, User } from './db.ts';
import { judge } from './people.ts';
import { tool } from './tools.ts';
import { Refusal, type World } from './world.ts';

/** A request, with what the route says about it. */
export interface Sent {
	operation: string;
	method: string;
	path: string;
	params: Record<string, string | undefined>;
	summary: string;
	/** `always` is for everybody with a passkey, and `on` for those who turned it on. */
	asks: 'always' | 'on' | undefined;
	body: unknown;
	user: User;
	origin: string;
	/** The `Firstline-Passkey` header. */
	answer: string | null;
}

/** What each operation would only sometimes let act. The server's list says why, in `internal/api/signed.go`. */
const sendsMore = ({ method = 'GET', headers = {} }: MonitorConfig = {}) =>
	!['', 'GET', 'HEAD'].includes(method) || Object.values(headers).some((v) => v.includes('{{'));
const hasAddress = ({ kind, config }: Partial<Channel> & { config?: unknown }) =>
	!!config && ['webhook', 'ntfy', 'webpush'].includes(kind ?? '');

function applies(world: World, { operation, params, body, user }: Sent): boolean {
	const input = (body ?? {}) as Record<string, never>;
	const isAdmin = (id?: string) => world.db.users.find((u) => u.id === id)?.role === 'admin';
	switch (operation) {
		case 'decideToolCall':
			return input['approve'] === true && world.find(world.db.toolCalls, params['id']!).status === 'pending_approval';
		case 'runTool':
			return (
				judge(world, { tool: params['tool']!, mode: 'assist', args: input['args'] ?? {}, incidentId: params['id']! }).effect ===
				'ask'
			);
		case 'updateSettings':
			return ['responder', 'publish'].includes(params['section']!);
		case 'createMonitor':
		case 'updateMonitor':
			return sendsMore(input['config']);
		case 'importMonitors':
			return (input['monitors'] as unknown as { config: MonitorConfig }[]).some(({ config }) => sendsMore(config));
		case 'createChannel':
			return hasAddress(input) && isAdmin(params['id']);
		case 'updateChannel':
			return hasAddress(input) && isAdmin(world.find(world.db.channels, params['id']!).userId);
		default:
			return !!user;
	}
}

/** The two that the server words itself. Everything else is named by its summary and its path. */
function wordsOf(world: World, { operation, summary, method, path, params, body }: Sent): string {
	if (operation === 'decideToolCall')
		return withApproval(world.find(world.db.toolCalls, params['id']!), world.db.runners).approvalAction ?? '';
	if (operation === 'runTool') {
		const { reason: _, runner, ...args } = (body as { args: { runner?: string; reason?: string } }).args;
		const { name = params['tool']!, class: risk = 'operate' } = tool(params['tool']!) ?? {};
		return approvalAction({ tool: name, class: risk, args }, runner);
	}
	const given = (body ?? {}) as { name?: string; on?: boolean };
	const person = world.db.users.find((u) => u.id === params['id']);
	const setting = given.on === undefined ? given.name : given.on ? 'on' : 'off';
	const about = person ? `${person.name} (${person.id})` : setting;
	return `${summary}${about ? `: ${about}` : ''}\n${method} ${path}`;
}

/**
 * Whether a passkey has to agree to a request, and did. It only knows that the browser asked somebody about the same
 * request, because nobody's account is in here. Throws the question if it isn't so.
 */
export function confirming(world: World) {
	const asked = new Map<string, string>();
	return (sent: Sent): string | undefined => {
		const { user, origin, answer } = sent;
		const domain = new URL(origin).hostname;
		const keys = world.db.passkeys.filter((it) => it.userId === user.id && it.domain === domain);
		if (!sent.asks || !keys.length || (sent.asks === 'on' && !user.signsApprovals) || !applies(world, sent)) return undefined;
		const request = JSON.stringify([user.id, sent.operation, sent.path, sent.body, wordsOf(world, sent)]);
		const { id = '', key } = answer
			? (JSON.parse(atob(answer.replaceAll('-', '+').replaceAll('_', '/'))) as { id: string; key: string })
			: {};
		const was = asked.get(id);
		asked.delete(id);
		const used = keys.find((it) => it.credential === key);
		if (used && was === request) {
			const at = world.now();
			Object.assign(used, { lastUsedAt: at, ...(handheld(navigator.userAgent) && { phoneUsedAt: at }) });
			return used.name;
		}
		const next = world.id('pkr');
		asked.set(next, request);
		const why = !answer
			? undefined
			: was && !used
				? "This passkey isn't one of yours here; use one from your profile."
				: 'This changed while you were looking. Read it again.';
		const passkey: PasskeyAsk = {
			...{ id: next, domain, action: wordsOf(world, sent), keys: keys.map((it) => it.credential) },
			challenge: btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(32)))),
			...(why && { why })
		};
		throw new Refusal(403, 'this needs your passkey', undefined, { passkey });
	};
}
