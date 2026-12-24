import type { Channel, ChannelField } from '#lib/api/index.ts';
import { missing, type ProviderField, type Way } from '#lib/config/catalog.ts';

/** A kind of channel or of secret store. */
type Asks = { fields: readonly ProviderField[] };

/** What each field of a kind starts as: its default, or empty. */
export function startValues(kind: Asks): Record<string, string> {
	return Object.fromEntries(kind.fields.map((field) => [field.name, field.default ?? (field.type === 'boolean' ? 'false' : '')]));
}

/** The `config` of a channel or a store from what was typed. Optional fields left empty aren't sent. */
export function channelConfig(kind: Asks, typed: Record<string, string>): Record<string, string> {
	return Object.fromEntries(
		kind.fields.flatMap((field) => {
			const value = (typed[field.name] ?? '').trim();
			return value || field.required ? [[field.name, value]] : [];
		})
	);
}

/** The fields that one way to connect a kind has. Most kinds only have one way, with all of them. */
export const fieldsOf = (kind: Asks, way: Way | undefined): readonly ProviderField[] =>
	way ? kind.fields.filter((field) => way.fields.includes(field.name)) : kind.fields;

/** What a bot needs before it knows which chat it's for, or undefined while some of that is missing. */
export function botConfig(fields: readonly ProviderField[], address: string, typed: Record<string, string>) {
	const needed = fields.filter((field) => field.required && field.name !== address);
	const config = channelConfig({ fields: needed }, typed);
	return Object.values(config).every(Boolean) ? config : undefined;
}

const inputs: Record<ChannelField['type'], { type: string; mono: boolean; autocomplete: string }> = {
	text: { type: 'text', mono: true, autocomplete: 'off' },
	secret: { type: 'password', mono: true, autocomplete: 'off' },
	url: { type: 'url', mono: true, autocomplete: 'off' },
	email: { type: 'email', mono: false, autocomplete: 'email' },
	phone: { type: 'tel', mono: false, autocomplete: 'tel' },
	number: { type: 'number', mono: false, autocomplete: 'off' },
	boolean: { type: 'checkbox', mono: false, autocomplete: 'off' },
	select: { type: 'select', mono: false, autocomplete: 'off' }
};
export const inputFor = (field: Pick<ProviderField, 'type'>) => inputs[field.type as ChannelField['type']];

/** The body that keeps a channel as it is, for changing one thing about it. */
export function channelBody(channel: Channel) {
	const { kind, name, position, urgentOnly, enabled } = channel;
	return { kind, name, position, urgentOnly, enabled };
}

export type Reach = 'ok' | 'urgent-only' | 'none' | 'failing';

/** Whether someone's channels would reach them, and how sure that is. */
export function reach(channels: readonly Channel[]): Reach {
	const on = channels.filter((channel) => channel.enabled);
	if (!on.length) return 'none';
	const working = on.filter((channel) => !channel.lastError && !missing('channels', channel.kind));
	if (!working.length) return 'failing';
	return working.every((channel) => channel.urgentOnly) ? 'urgent-only' : 'ok';
}
