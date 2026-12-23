import integrations from '../lib/config/integrations.json' with { type: 'json' };
import type { ChannelField, ChannelKindInfo } from './db.ts';

const unavailable: Record<string, string> = { twilio_sms: 'Twilio needs an address it can reach from the internet.' };

/** Every way to reach people, with the fields the server asks for. */
export const channelKinds: ChannelKindInfo[] = integrations.channels.map(({ kind, name, description, capabilities, fields }) => ({
	...{ kind, name, description, fields: fields as ChannelField[] },
	canAck: (capabilities as string[]).includes('ack'),
	available: !unavailable[kind],
	...(unavailable[kind] && { unavailable: unavailable[kind] })
}));
