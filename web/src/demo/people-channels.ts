import integrations from '../lib/config/integrations.json' with { type: 'json' };
import type { Display } from '../lib/config/catalog.ts';
import type { ChannelField, ChannelKindInfo } from './db.ts';

const unavailable: Record<string, string> = { twilio_sms: 'Twilio needs an address it can reach from the internet.' };

/** Every way to reach people, with the fields the server asks for. */
export const channelKinds: ChannelKindInfo[] = integrations.channels.map(({ kind, name, description, capabilities, fields }) => ({
	...{ kind, name, description, fields: fields as ChannelField[] },
	canAck: (capabilities as string[]).includes('ack'),
	available: !unavailable[kind],
	...(unavailable[kind] && { unavailable: unavailable[kind] })
}));

/** Where a channel goes, as its owner sees it in the list. */
export function summaryOf(kind: string, config: unknown): string {
	const display: Display | undefined = integrations.channels.find((k) => k.kind === kind)?.display;
	const chat = display?.chat && (config as Record<string, string> | undefined)?.[display.chat.address];
	return chat ? `chat ${chat}` : (channelKinds.find((k) => k.kind === kind)?.name ?? kind);
}

/** The fields of the way to connect a kind that the settings are for, or undefined if they mix two. */
export function fieldsAsked(kind: string, given: Record<string, string>): readonly ChannelField[] | undefined {
	const fields = channelKinds.find((k) => k.kind === kind)?.fields ?? [];
	const display: Display | undefined = integrations.channels.find((k) => k.kind === kind)?.display;
	if (!display?.ways) return fields;
	const way = display.ways.find((w) => Object.keys(given).every((name) => !given[name] || w.fields.includes(name)));
	return way && fields.filter((field) => way.fields.includes(field.name));
}

/** What a chat app knows: somebody's account, the chats that its bot is in, and whether people send the code themselves. */
const chatApps = {
	telegram: { account: '143', sends: false, rooms: [], add: '' },
	slack: {
		account: 'U0EXAMPLE01',
		sends: true,
		rooms: [
			{ id: 'C0EXAMPLE01', name: '#on-call' },
			{ id: 'C0EXAMPLE02', name: '#incidents' }
		],
		add: ''
	},
	discord: {
		account: '@200000000000000001',
		sends: true,
		rooms: [
			{ id: '100000000000000001', name: '#on-call in Harbour Lane' },
			{ id: '100000000000000002', name: '#incidents in Harbour Lane' }
		],
		add: 'https://example.invalid/invite'
	}
};
export const chatApp = (kind: string) => chatApps[kind as keyof typeof chatApps] ?? chatApps.telegram;
