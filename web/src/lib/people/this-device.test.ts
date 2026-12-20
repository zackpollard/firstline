import { expect, it } from 'vitest';
import type { Channel } from '#lib/api/index.ts';
import { channelOf, endpointHash } from './this-device.ts';

it('knows the channel of this browser by the hash that the server keeps', async () => {
	const endpoint = 'https://push.example.com/ü';
	const hash = '99210f5f11cb2f604040d0f47be611e16475889dc345de2a36c89ed60f08b57d'; // From sha256sum.
	expect(await endpointHash(endpoint)).toBe(hash);
	const channels = [{ id: 'a' }, { id: 'b', endpointHash: hash }] as Channel[];
	expect(channelOf(channels, hash)?.id).toBe('b');
	expect(channelOf(channels, await endpointHash(`${endpoint}2`))).toBeUndefined();
	expect(channelOf(channels, undefined)).toBeUndefined();
});
