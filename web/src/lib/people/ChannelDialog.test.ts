import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ChannelKindInfo } from '#lib/api/index.ts';
import type { Provider } from '#lib/config/catalog.ts';
import ChannelDialog from './ChannelDialog.svelte';

/** A made-up app that has a bot, and a simple address to send to. */
const provider = vi.hoisted((): Provider => {
	const field = (name: string, label: string, type: string, required = false) => ({ name, label, type, required });
	return {
		...{ kind: 'intercom', name: 'Intercom', description: 'Talk to the house.', capabilities: ['chat', 'ack'] },
		fields: [
			field('key', 'Bot key', 'secret', true),
			field('room', 'Room', 'text', true),
			{ ...field('topics', 'One thread per incident', 'boolean'), default: 'true' },
			field('approve', 'Approve from this chat', 'boolean'),
			field('speaker', 'Speaker address', 'secret', true)
		],
		display: {
			chat: { address: 'room', approval: 'approve', help: 'Send the bot the code.', rooms: true },
			ways: [
				{
					...{ label: 'a bot', fields: ['key', 'room', 'topics', 'approve'] },
					steps: [{ say: 'Add a bot to the house.', code: { label: 'Bot', text: 'name: Firstline' } }]
				},
				{ label: 'a speaker', help: 'Only reads pages out.', fields: ['speaker'] }
			]
		}
	};
});
const post = vi.hoisted(() => vi.fn());
vi.mock('#lib/config/catalog.ts', async (load) => {
	const real = await load<typeof import('#lib/config/catalog.ts')>();
	return { ...real, providerOf: () => provider, nameOf: () => provider.name };
});
vi.mock('#lib/api/index.ts', async (load) => ({
	...(await load<typeof import('#lib/api/index.ts')>()),
	api: { POST: post },
	call: (value: unknown) => value
}));
vi.mock('#lib/session.svelte.ts', () => ({ session: { me: { signingInForce: false } } }));
vi.mock('qrcode', () => ({ toDataURL: async () => 'data:image/png;base64,AAAA' }));

const kind = { ...provider, canAck: true, available: true } as unknown as ChannelKindInfo;
const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name });
const type = (label: RegExp, value: string) => fireEvent.input(screen.getByLabelText(label), { target: { value } });
const saved = () => post.mock.calls.find(([path]) => path === '/api/v1/users/{id}/channels')![1].body;

beforeEach(() => {
	post.mockImplementation((path: string, { body }) => {
		if (path === '/api/v1/channels/rooms') return { rooms: [{ id: 'hall', name: 'Hall' }], add: 'https://example.invalid/add' };
		if (path === '/api/v1/channels/link')
			return body.code ? { account: '@sam' } : { link: 'https://example.invalid/bot', text: 'the-code', code: 'the-code' };
		return { ...body, id: 'chn_1' };
	});
});
afterEach(() => {
	cleanup();
	post.mockReset();
});

describe('a kind with several ways to connect it', () => {
	async function adding() {
		render(ChannelDialog, { open: true, kinds: [kind], userId: 'usr_sam', self: true, onsaved: async () => {} });
		(await screen.findByRole('button', { name: /^Intercom/ })).click();
		await screen.findByText('Connect it with');
	}

	it('asks for one way at a time, and sends only that', async () => {
		await adding();
		expect(screen.getByText('Add a bot to the house.')).toBeTruthy();
		expect(screen.queryByLabelText(/^Speaker address/)).toBeNull();
		await type(/^Bot key/, 'left over');
		await fireEvent.click(screen.getByRole('radio', { name: /^A speaker/ }));
		expect(screen.queryByText('Add a bot to the house.')).toBeNull();
		expect(screen.queryByRole('button', { name: 'Link my account' })).toBeNull();
		await type(/^Speaker address/, 'https://example.invalid/speak');
		button('Add channel').click();
		await waitFor(() => expect(saved()).toMatchObject({ kind: 'intercom' }));
		expect(saved().config).toEqual({ speaker: 'https://example.invalid/speak' });
	});

	it('finds the chat and links the account with what was entered', async () => {
		await adding();
		expect(button('Find a chat').disabled && button('Link my account').disabled).toBe(true);
		await type(/^Bot key/, 'secret');
		button('Link my account').click();
		await waitFor(() => expect(screen.getByLabelText<HTMLInputElement>(/^Room/).value).toBe('@sam'), { timeout: 3_000 });
		button('Find a chat').click();
		const chats = await screen.findByLabelText<HTMLSelectElement>('Chats of the bot');
		expect(chats.selectedOptions[0]!.text).toBe('Your private chat');
		await fireEvent.change(chats, { target: { value: 'hall' } });
		expect(screen.getByLabelText<HTMLInputElement>(/^Room/).value).toBe('hall');
		expect([...chats.options].map((option) => option.text)).toContain('Your private chat');
		expect(screen.getByRole<HTMLAnchorElement>('link', { name: 'Add the bot to another chat' }).href).toBe(
			'https://example.invalid/add'
		);
		expect(post).toHaveBeenCalledWith('/api/v1/channels/rooms', { body: { kind: 'intercom', config: { key: 'secret' } } });
		await fireEvent.click(screen.getByRole('checkbox', { name: /Approve from this chat/ }));
		button('Add channel').click();
		await waitFor(() => expect(saved()).toMatchObject({ linkCode: 'the-code' }));
		expect(saved().config).toEqual({ key: 'secret', room: 'hall', topics: 'true', approve: 'true' });
	});

	it('does not count a link for another bot', async () => {
		await adding();
		await type(/^Bot key/, 'secret');
		button('Link my account').click();
		await screen.findByText('Linked. Save this channel to finish.', undefined, { timeout: 3_000 });
		await type(/^Bot key/, 'another');
		button('Add channel').click();
		await waitFor(() => expect(saved().config).toMatchObject({ key: 'another' }));
		expect(saved().linkCode).toBeUndefined();
	});
});
