import type { Source } from '#lib/api/index.ts';
import { exampleMessage, mappingOf } from './webhook.ts';

export type SourceKind = Exclude<Source['kind'], 'builtin'>;

/** The tools Firstline can listen to, in the order people are likely to have them. */
export const sourceKinds: { value: SourceKind; label: string; help: string }[] = [
	{ value: 'kuma', label: 'Uptime Kuma', help: 'Every monitor becomes a check.' },
	{ value: 'healthchecks', label: 'Healthchecks', help: 'Every scheduled job becomes a check.' },
	{ value: 'netdata', label: 'Netdata', help: 'Alarms about disks, memory and everything else on a host.' },
	{ value: 'alertmanager', label: 'Alertmanager', help: 'Alerts from Prometheus.' },
	{ value: 'grafana', label: 'Grafana', help: "Alerts from Grafana's own alerting." },
	{
		value: 'webhook',
		label: 'Something else',
		help: 'Anything that can send JSON to an address, such as Home Assistant or a script.'
	}
];

/** Stands in for an address the server no longer knows. */
export const NO_ADDRESS = 'YOUR-ADDRESS';

export interface Step {
	/** Markdown, written here and never taken from anywhere else. */
	say: string;
	code?: { label: string; text: string };
}

export interface Setup {
	steps: Step[];
	/** How to try it, and what to expect then. */
	test: Step;
	/** Worth knowing, but not a step. */
	notes: Step[];
}

/** Both the up and the down message of Healthchecks. It escapes `$NAME_JSON` by itself and nothing else. */
export const healthchecksBody =
	'{"code":"$CODE","name":$NAME_JSON,"slug":"$SLUG","status":"$STATUS","now":"$NOW","tags":"$TAGS"}';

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

export function netdataSender(address: string): string {
	return `SEND_CUSTOM="YES"
DEFAULT_RECIPIENT_CUSTOM="firstline"
custom_sender() {
    curl --fail --silent --show-error --max-time 10 \\
        --retry 5 --retry-max-time 60 --retry-connrefused \\
        --data-urlencode "host=$host" --data-urlencode "chart=$chart" \\
        --data-urlencode "name=$name" --data-urlencode "status=$status" \\
        --data-urlencode "when=$when" --data-urlencode "info=$info" \\
        --data-urlencode "goto_url=$goto_url" --data-urlencode "alarm_id=$alarm_id" \\
        ${shellQuoted(address)}
}`;
}

/** What to do in the other tool, with the address filled in. */
export function setupFor(kind: SourceKind, address: string = NO_ADDRESS, config?: unknown): Setup {
	const paste = (label: string): Step['code'] => ({ label, text: address });
	switch (kind) {
		case 'kuma':
			return {
				steps: [
					{ say: 'In Uptime Kuma, open **Settings**, then **Notifications**, and choose **Setup Notification**.' },
					{ say: 'Choose **Webhook** as the type, and paste this as the **Post URL**.', code: paste('Post URL') },
					{ say: 'Leave the method on **POST** and the request body on **Preset - application/json**.' },
					{ say: 'Turn on **Default enabled** and **Apply on all existing monitors**, then save.' }
				],
				test: {
					say: 'Press **Test** in Kuma. This source then shows that it was heard from. Each check turns up the first time its monitor goes down or comes back.'
				},
				notes: []
			};
		case 'healthchecks':
			return {
				steps: [
					{ say: 'In your Healthchecks project, open **Integrations** and add a **Webhook**.' },
					{
						say: 'Set the method to **POST** and paste this address, both for **when a check goes down** and for **when a check goes up**.',
						code: paste('URL')
					},
					{
						say: 'Paste this as the **request body**, in both places too.',
						code: { label: 'Request body', text: healthchecksBody }
					},
					{ say: 'Save it, and check that the integration is switched on for your checks.' }
				],
				test: {
					say: 'Press **Test** beside the integration. This source then shows that it was heard from. Each check turns up the first time it goes down or comes back.'
				},
				notes: [
					{
						say: 'Tags such as `host=atlas` become labels that rules can match.'
					},
					{
						say: "Healthchecks before 3.3 doesn't know `$NAME_JSON`. There, leave the body empty and use this address instead.",
						code: {
							label: 'URL for older versions',
							text: `${address}?code=$CODE&name=$NAME&slug=$SLUG&status=$STATUS&now=$NOW&tags=$TAGS`
						}
					}
				]
			};
		case 'netdata':
			return {
				steps: [
					{
						say: 'On each host that runs Netdata, open its notification settings. This command finds the right file.',
						code: { label: 'Open the file', text: 'cd /etc/netdata && sudo ./edit-config health_alarm_notify.conf' }
					},
					{
						say: 'Paste this at the very end of the file and save it.',
						code: { label: 'End of health_alarm_notify.conf', text: netdataSender(address) }
					}
				],
				test: {
					say: 'Run this on the host. It sends a warning, a critical and a clear for a check called `test_alarm`, which you can forget afterwards.',
					code: {
						label: 'Send a test',
						text: 'sudo su -s /bin/bash netdata -c "/usr/libexec/netdata/plugins.d/alarm-notify.sh test"'
					}
				},
				notes: [
					{ say: 'If Netdata was installed as a static build, both paths start with `/opt/netdata`.' },
					{ say: "Netdata Cloud's own webhook doesn't work here, because its alerts don't say which host they're from." }
				]
			};
		case 'alertmanager':
			return {
				steps: [
					{
						say: 'Add a receiver to `alertmanager.yml`.',
						code: {
							label: 'alertmanager.yml',
							text: `receivers:\n  - name: firstline\n    webhook_configs:\n      - url: ${JSON.stringify(address)}\n        send_resolved: true`
						}
					},
					{
						say: 'Send alerts to it. This sends everything; use a child route for only some of them.',
						code: { label: 'alertmanager.yml', text: 'route:\n  receiver: firstline' }
					},
					{ say: 'Reload Alertmanager.' }
				],
				test: { say: 'Each alert turns up as a check the first time it fires or resolves.' },
				notes: [
					{
						say: 'A `severity` label of `warning` or `info` counts as degraded, `none` never counts, and anything else counts as an outage.'
					}
				]
			};
		case 'grafana':
			return {
				steps: [
					{ say: 'In Grafana, open **Alerting**, then **Contact points**, and add one with the integration **Webhook**.' },
					{ say: 'Paste this as the **URL**, with **POST** as the HTTP method.', code: paste('URL') },
					{ say: 'Leave **Disable resolved message** off, so Firstline hears when things recover.' },
					{ say: 'Under **Notification policies**, send your alerts to this contact point.' }
				],
				test: {
					say: 'Press **Test** on the contact point. This source then shows that it was heard from. Each alert turns up as a check the first time it fires.'
				},
				notes: [
					{
						say: 'A `severity` label of `warning` or `info` counts as degraded, `none` never counts, and anything else counts as an outage.'
					}
				]
			};
		case 'webhook': {
			const mapping = mappingOf(config);
			const body = JSON.stringify(exampleMessage(mapping));
			const listed = (words: string[]) => words.map((word) => `\`${word}\``).join(', ');
			return {
				steps: [
					{ say: 'Have your tool send a POST request to this address whenever something changes.', code: paste('Address') },
					{
						say: `The message is JSON like this one. \`${mapping.state}\` says whether it's broken (${listed(mapping.firing)}) or fine (${listed(mapping.ok)}).`,
						code: {
							label: 'An example to run',
							text: `curl ${shellQuoted(address)} \\\n  -H 'Content-Type: application/json' \\\n  -d ${shellQuoted(body)}`
						}
					}
				],
				test: {
					say: 'Run the example. A check called “Garage freezer” turns up and fires. Send it again with a word for fine, or forget the check, when you have seen it.'
				},
				notes: [
					{
						say: `\`${mapping.key}\` has to stay the same for the same thing, because that's how Firstline knows it again. It's the only required field besides \`${mapping.state}\`.`
					}
				]
			};
		}
	}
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

/** What a person would call a new source of this kind. */
export const usualName = (kind: SourceKind) => (kind === 'webhook' ? '' : sourceKinds.find((k) => k.value === kind)!.label);
