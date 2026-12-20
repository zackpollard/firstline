import type { AuditEntry } from '#lib/api/index.ts';

/**
 * What the audit log's actions mean, after the name of who did it and before the name of the object:
 * "Priya Raman saved the rota Primary". In braces is what to say when the object's name isn't known.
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
	'channel.delete': 'deleted a paging channel',
	'policy.replace': 'changed what the responder may do',
	'grant.delete': 'took back a standing approval',
	'responder.install': 'started installing Claude Code',
	'mcp.put': 'saved the tool server',
	'mcp.delete': 'disconnected a tool server',
	'runner.token': 'made an enrolment command for {a host}',
	'runner.enroll': 'enrolled the host',
	'runner.revoke': 'cut off the host',
	'runner.delete': 'removed a host',
	'secret.put': 'stored the secret',
	'secret.delete': 'deleted the secret',
	'token.create': 'created the API token',
	'token.revoke': 'revoked an API token',
	'user.create': 'added {a person who left}',
	'user.update': 'changed the account of {someone who left}',
	'user.delete': 'removed an account',
	'user.password': 'changed the password of {someone who left}',
	'user.password.reset': 'set a new password for {someone who left}',
	'user.oidc.link': 'linked single sign-on to the account of {someone who left}',
	'user.oidc.create': 'added {a person who left} through single sign-on',
	'user.oidc.role': 'changed the role of {someone who left}',
	'user.oidc.unlink': 'removed the single sign-on link of {someone who left}',
	'user.setup': 'set up Firstline',
	'session.create': 'signed in',
	'session.end': 'signed out',
	'config.apply': 'applied the config files',
	'component.save': 'saved the component',
	'component.create': 'added the component',
	'component.update': 'changed the component',
	'component.delete': 'deleted a component',
	'component.override': 'set the status of {a component} by hand',
	'group.save': 'saved the group',
	'group.delete': 'deleted a group',
	'source.create': 'added the alert source',
	'source.update': 'changed the alert source',
	'source.rotate': 'replaced the address of the alert source',
	'source.delete': 'deleted an alert source',
	'monitor.create': 'added the monitor',
	'monitor.update': 'changed the monitor',
	'monitor.delete': 'deleted a monitor',
	'check.configure': 'changed how a check counts',
	'check.delete': 'deleted a check',
	'checkrules.replace': 'changed the rules that sort checks',
	'check_rules.replace': 'changed the rules that sort checks',
	'runbook.save': 'saved the runbook',
	'runbook.delete': 'deleted a runbook',
	'maintenance.create': 'planned maintenance',
	'maintenance.update': 'changed maintenance',
	'maintenance.start': 'started maintenance',
	'maintenance.complete': 'finished maintenance',
	'maintenance.cancel': 'cancelled maintenance',
	'subscription.create': 'added a webhook',
	'subscription.delete': 'removed a subscriber',
	'update.edit': 'edited a public update'
};

/** The same for what people do to their own account, which reads oddly with their name in it twice. */
const ownAccount: Record<string, string> = {
	'user.update': 'changed their own profile',
	'user.password': 'changed their password',
	'user.password.reset': 'set a new password for themselves',
	'user.oidc.link': 'linked their account to single sign-on',
	'user.setup': 'set up Firstline'
};

const sections: Record<string, string> = {
	statusPage: 'status page',
	correlation: 'detection',
	paging: 'paging',
	responder: 'responder',
	publish: 'publishing',
	retention: 'retention'
};

/**
 * The action in words, in pieces: what comes before the object's name, the name, and what comes after.
 * Unknown actions are spelled out, so a newer server still reads well.
 */
export function auditAction(
	entry: Pick<AuditEntry, 'action' | 'objectKind' | 'objectId'> & { actor?: AuditEntry['actor'] },
	name?: string
): { before: string; name?: string; after?: string } {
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

/** A name the entry carries itself, for things that may be gone by now. */
export function nameInData(data: unknown): string | undefined {
	if (typeof data !== 'object' || data === null) return undefined;
	const { name, title } = data as Record<string, unknown>;
	const found = name ?? title;
	return typeof found === 'string' && found ? found : undefined;
}

/** What else the entry recorded, as pairs to show. */
export function auditDetails(data: unknown): [string, string][] {
	if (typeof data !== 'object' || data === null) return [];
	return Object.entries(data).flatMap(([key, value]) =>
		key === 'name' || key === 'title'
			? []
			: [[key, typeof value === 'string' ? value : JSON.stringify(value)] as [string, string]]
	);
}
