import type { ChannelField, ChannelKindInfo } from './db.ts';

type Extra = Partial<ChannelField>;
const field = (name: string, label: string, type: ChannelField['type'], extra: Extra = {}): ChannelField => ({
	...{ name, label, type, required: true },
	...extra
});
const optional = { required: false };
const twilio = [
	field('accountSid', 'Account SID', 'text'),
	field('authToken', 'Auth token', 'secret'),
	field('from', 'From', 'phone', { help: 'One of your Twilio numbers.' }),
	field('to', 'To', 'phone')
];

const kind = (
	id: string,
	name: string,
	description: string,
	canAck: boolean,
	fields: ChannelField[],
	unavailable?: string
): ChannelKindInfo => ({
	kind: id,
	name,
	description,
	canAck,
	fields,
	available: !unavailable,
	...(unavailable && { unavailable })
});

/** Every way to reach people, with the fields the server asks for. */
export const channelKinds: ChannelKindInfo[] = [
	kind('pushover', 'Pushover', 'Repeats until acknowledged.', true, [
		field('token', 'Application token', 'secret'),
		field('user', 'User key', 'secret'),
		field('device', 'Device', 'text', { ...optional, help: 'Leave it empty for all your devices.' })
	]),
	kind('ntfy', 'ntfy', 'Publish to a topic with a token or a username and password.', false, [
		field('server', 'Server', 'url', { ...optional, default: 'https://ntfy.sh' }),
		field('topic', 'Topic', 'text'),
		field('token', 'Access token', 'secret', optional),
		field('username', 'Username', 'text', optional),
		field('password', 'Password', 'secret', optional)
	]),
	kind('telegram', 'Telegram', 'Work an incident and talk to the responder in chat.', true, [
		field('botToken', 'Bot token', 'secret'),
		field('chatId', 'Numeric chat ID', 'text'),
		field('topics', 'One topic per incident', 'boolean', {
			...optional,
			default: 'true',
			help: 'Requires permission to manage topics in a forum group.'
		}),
		field('approve', 'Approve from this chat', 'boolean', {
			...optional,
			help: 'Anyone who can use this Telegram account on an unlocked phone can approve.'
		})
	]),
	kind('email', 'Email', 'Send a text and HTML email.', false, [field('to', 'Email address', 'email')]),
	kind('webpush', 'Web Push', "Send to this browser's push subscription.", false, [
		field('endpoint', 'Subscription endpoint', 'url'),
		field('keys.auth', 'Authentication key', 'secret'),
		field('keys.p256dh', 'Browser public key', 'text'),
		field('expirationTime', 'Expiration time', 'number', optional)
	]),
	kind(
		'twilio_sms',
		'Twilio SMS',
		'Send a text message.',
		false,
		twilio,
		'Twilio needs an address it can reach from the internet.'
	),
	kind('twilio_voice', 'Twilio Voice', 'Call and ask the recipient to press 1.', true, twilio),
	kind('discord', 'Discord', 'Post to a Discord channel.', false, [field('url', 'Webhook URL', 'secret')]),
	kind('slack', 'Slack', 'Post to a Slack channel.', false, [field('url', 'Webhook URL', 'secret')]),
	kind('webhook', 'Webhook', 'Send signed JSON to an HTTP endpoint.', false, [
		field('url', 'Webhook URL', 'url'),
		field('secret', 'Signing secret', 'secret')
	])
];
