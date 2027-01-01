import type { AuditEntry } from '#lib/api/index.ts';
import { nameOf } from '#lib/config/catalog.ts';

/**
 * What the audit log's actions mean, after the name of who did it and before the name of the object:
 * "Priya Raman saved the rota Primary". Braces hold its place in the middle of a sentence, and what to say
 * there when it has no name.
 */
const actions: Record<string, string> = {
	'rota.put': 'saved the rota',
	'rota.delete': 'deleted the rota',
	'rota.override': 'arranged cover on the rota {that is gone now}',
	'rota_override.add': 'arranged cover on a rota',
	'rota_override.delete': 'took back cover on a rota',
	'escalation.put': 'saved the escalation policy',
	'escalation.delete': 'deleted the escalation policy',
	'channel.put': 'saved the paging channel',
	'channel.pair': 'paired the app as the paging channel',
	'channel.move': 'gave a new push address to the paging channel',
	'channel.delete': 'deleted the paging channel',
	'policy.replace': 'changed what the responder may do',
	'rule.suggest': 'suggested the rule',
	'rule.approve': 'approved the suggested rule',
	'rule.decline': 'declined the suggested rule',
	'grant.delete': 'took back a standing approval',
	'mcp.put': 'saved the tool server',
	'mcp.delete': 'disconnected the tool server',
	'runner.token': 'made an enrolment command for {a host}',
	'runner_token.withdraw': 'withdrew the enrolment command for {a host}',
	'runner.enroll': 'enrolled the host',
	'runner.revoke': 'cut off the host',
	'runner.delete': 'removed the host',
	'secret.put': 'stored the secret',
	'secret.delete': 'deleted the secret',
	'secret.use': 'read the secret {that is gone now} for a request or a script',
	'secret.once': 'allowed one run of a script to get the secret {that is gone now}',
	'store.test': 'tested the login of the secret store',
	'store.search': 'searched the names of the keys in the secret store',
	'requests.put': 'changed the requests, the access to secrets or the secret stores',
	'request.try': 'tried the request',
	'token.create': 'created the API token',
	'token.revoke': 'revoked the API token',
	'user.create': 'added {a person who left}',
	'user.update': 'changed the account of {someone who left}',
	'user.delete': 'deleted the account of {someone who left}',
	'user.password': 'changed the password of {someone who left}',
	'user.password.reset': 'set a new password for {someone who left}',
	'user.oidc.link': 'linked single sign-on to the account of {someone who left}',
	'user.oidc.create': 'added {a person who left} through single sign-on',
	'user.oidc.role': 'changed the role of {someone who left}',
	'user.oidc.unlink': 'removed the single sign-on link of {someone who left}',
	'user.setup': 'set up Firstline',
	'passkey.add': 'added the passkey',
	'passkey.rename': 'renamed a passkey to {another name}',
	'passkey.remove': 'removed the passkey',
	'passkey.confirm': 'confirmed with the passkey {that is gone now}',
	'passkey.approvals': 'changed whether approving takes the passkey of {someone who left}',
	'approval.signed': 'approved {an action} with their passkey',
	'session.create': 'signed in',
	'session.end': 'signed out',
	'config.apply': 'applied the config files',
	'component.save': 'saved the component',
	'component.create': 'added the component',
	'component.update': 'changed the component',
	'component.delete': 'deleted the component',
	'component.override': 'set the status of {a component} by hand',
	'group.save': 'saved the group',
	'group.delete': 'deleted the group',
	'source.create': 'added the alert source',
	'source.update': 'changed the alert source',
	'source.rotate': 'replaced the address of the alert source',
	'source.delete': 'deleted the alert source',
	'monitor.create': 'added the monitor',
	'monitor.update': 'changed the monitor',
	'monitor.rotate': 'replaced the address of the heartbeat',
	'monitor.delete': 'deleted the monitor',
	'monitor.import': 'brought in the monitor',
	'monitor.try': 'tried {an app report} before it was saved',
	'monitor.use': 'put {a monitor} to use',
	'ping_key.set': 'set the ping key',
	'check.configure': 'changed the settings of {a check}',
	'check.delete': 'deleted the check',
	'checkrules.replace': 'changed the rules that sort checks',
	'check_rules.replace': 'changed the rules that sort checks',
	'runbook.save': 'saved the runbook',
	'runbook.delete': 'deleted the runbook',
	'runbook.adopt': "took over a plugin's draft, the runbook",
	'plugin.look': 'tried a file with code for the plugin',
	'plugin.install': 'installed the plugin',
	'plugin.update': 'updated the plugin',
	'plugin.back': 'took the plugin {that is gone now} back to the version before',
	'plugin.enable': 'switched on the plugin',
	'plugin.disable': 'switched off the plugin',
	'plugin.remove': 'removed the plugin',
	'plugins.unlock': "let plugins' code run without the lock around its process",
	'plugins.lock': "let plugins' code run only with the lock around its process",
	'maintenance.schedule': 'planned the maintenance',
	'maintenance.edit': 'changed the maintenance',
	'maintenance.start': 'started the maintenance',
	'maintenance.complete': 'finished the maintenance',
	'maintenance.cancel': 'cancelled the maintenance',
	'subscription.create': 'added a webhook',
	'subscription.delete': 'removed a subscriber or webhook',
	'update.edit': 'corrected a public update about {maintenance}'
};

/** The same for what people do to their own account, which reads oddly with their name in it twice. */
const ownAccount: Record<string, string> = {
	'user.update': 'changed their own profile',
	'user.password': 'changed their password',
	'user.password.reset': 'set a new password for themselves',
	'user.oidc.link': 'linked their account to single sign-on',
	'user.setup': 'set up Firstline',
	'passkey.approvals': 'changed whether approving takes their passkey'
};

const sections: Record<string, string> = {
	statusPage: 'status page',
	correlation: 'detection',
	paging: 'paging',
	responder: 'responder',
	publish: 'publishing',
	retention: 'retention'
};

/** What the sentence names already, in better words than its name. */
const inTheWords = new Set(['settings', 'engine', 'ping_key']);

/**
 * The action in words, in pieces: what comes before the object's name, the name, and what comes after.
 * Unknown actions are spelled out, so a newer server still reads well.
 */
export function auditAction(
	entry: Pick<AuditEntry, 'action' | 'objectKind' | 'objectId' | 'objectName'> & { actor?: AuditEntry['actor'] }
): { before: string; name?: string; after?: string } {
	if (entry.action === 'responder.install') return { before: `started installing ${nameOf('engines', entry.objectId)}` };
	const name = inTheWords.has(entry.objectKind) ? '' : entry.objectName;
	const own = entry.actor?.kind === 'user' && entry.actor.id === entry.objectId ? ownAccount[entry.action] : undefined;
	if (own) return { before: own };
	const section = entry.objectKind === 'settings' && sections[entry.objectId];
	const [object = '', verb = ''] = entry.action.split('.');
	const spaced = (text: string) => text.replaceAll('_', ' ');
	const said =
		actions[entry.action] ??
		(section ? `changed the ${section} settings` : verb ? `${spaced(object)}: ${spaced(verb)}` : spaced(object));
	const [, before, fallback, after] = /^(.*)\{(.+)\}(.*)$/.exec(said) ?? [];
	if (before === undefined) return { before: name ? `${said} ` : said, ...(name && { name }) };
	return name ? { before, name, ...(after && { after }) } : { before: `${before}${fallback}${after}` };
}

/** The ID of an object without a name, to tell it from others. Who signed in or which settings it was is said already. */
export const nameless = ({ objectKind, objectId, objectName }: Pick<AuditEntry, 'objectKind' | 'objectId' | 'objectName'>) =>
	objectName || inTheWords.has(objectKind) || objectKind === 'session' ? '' : objectId;

/** For checking a signature later, with what the docs say about that. Nobody can read it. */
const evidence = new Set(['publicKey', 'statement', 'clientData', 'authData', 'signature']);

/** What else the entry recorded, as pairs to show. */
export function auditDetails(data: unknown): [string, string][] {
	if (typeof data !== 'object' || data === null) return [];
	return Object.entries(data).flatMap(([key, value]) =>
		evidence.has(key) ? [] : [[key, typeof value === 'string' ? value : JSON.stringify(value)]]
	);
}
