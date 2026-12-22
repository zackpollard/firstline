import { expect, it } from 'vitest';
import { readHeader, secretsIn, secretsOf, wayInWords, wayOf, waysOf, writeHeader } from './template.ts';

it('reads and writes every header without changing it', () => {
	for (const [value, words] of [
		['Bearer {{secret.storage_token}}', 'Bearer, then storage_token'],
		['Basic {{secret.storage_token}}', 'Basic, then storage_token'],
		['{{secret.storage_token}}', 'storage_token alone'],
		['Token {{secret.storage_token}}', 'Other text, then storage_token'],
		['  key={{secret.a-b.c}}', 'Other text, then a-b.c'],
		['a={{secret.one}}; b={{secret.two}}', 'Text'],
		['{{secret.one}} ', 'Text'],
		['application/json', 'Text'],
		['', 'Text']
	] as const) {
		const header = readHeader('X-Key', value);
		expect(wayInWords(wayOf(header), header.secret)).toBe(words);
		expect(writeHeader(header)).toBe(value);
	}
});

it('never sends typed text in a header that signs in', () => {
	const typed = { ...readHeader('X-Odd', 'typed-credential'), name: 'authorization' };
	expect(waysOf(typed)).not.toContain('text');
	expect(() => writeHeader(typed)).toThrow('Pick a secret for the header authorization.');
	expect(writeHeader({ ...typed, secret: 'storage_token' })).toBe('Bearer {{secret.storage_token}}');
	expect(writeHeader(readHeader('Cookie', 'a={{secret.one}}; b={{secret.two}}'))).toBe('a={{secret.one}}; b={{secret.two}}');
});

it('finds secrets in headers and bodies', () => {
	expect([...secretsIn([{ A: 'Bearer {{secret.one}}' }, '{"key":"{{ secret.two }}"}', undefined])]).toEqual(['one', 'two']);
	expect(secretsIn(undefined).size).toBe(0);
	const spelled = { headers: { A: 'Bearer {{secret.one}}' }, body: String.raw`{"key":["\u007b{secret.\u0071ueue}}"]}` };
	expect([...secretsOf(spelled)]).toEqual(['one', 'queue']);
	expect(secretsOf({}).size).toBe(0);
});
