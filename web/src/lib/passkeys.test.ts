import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Passkey } from './api/index.ts';
import { doubt, explainPasskey, missing, suggestOneHere, tellBrowser, usedHere } from './passkeys.ts';

const IPHONE = 'Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148';
const WEBVIEW =
	'Mozilla/5.0 (Linux; Android 16; Pixel 9 Build/BP3A; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/143.0.0.0 Mobile Safari/537.36';
const LINUX = 'Mozilla/5.0 (X11; Linux x86_64; rv:146.0) Gecko/20100101 Firefox/146.0';

const agent = (text: string) => vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(text);
const browser = (functions: Partial<Record<keyof typeof PublicKeyCredential, unknown>> = {}) => {
	vi.stubGlobal('PublicKeyCredential', functions);
	Object.defineProperty(navigator, 'credentials', { configurable: true, value: {} });
};

beforeEach(() => localStorage.clear());
afterEach(() => {
	vi.unstubAllGlobals();
	Reflect.deleteProperty(navigator, 'credentials');
});

describe('whether there is any point in trying', () => {
	it('goes by the address first', () => {
		browser();
		expect(missing('http://localhost')).toBeUndefined();
		for (const other of ['', 'http://localhost:8080', 'https://localhost', 'https://firstline.example.com'])
			expect(missing(other), other).toBe('address');
	});

	it.each([
		[IPHONE, 'app'],
		[LINUX, 'browser']
	])('says what is wrong without the functions for it: %s', (text, why) => {
		agent(text);
		expect(missing(location.origin)).toBe(why);
	});

	it.each([
		['the browser inside an Android app', WEBVIEW, {}, 'app'],
		[
			'a computer without any',
			LINUX,
			{ getClientCapabilities: async () => ({ passkeyPlatformAuthenticator: false }) },
			'browser'
		],
		['a computer with one', LINUX, { getClientCapabilities: async () => ({ passkeyPlatformAuthenticator: true }) }, undefined],
		['a browser that says nothing about it', LINUX, { getClientCapabilities: async () => ({}) }, undefined],
		['one that refuses to say', LINUX, { getClientCapabilities: () => Promise.reject(new Error('no')) }, undefined],
		['one that knows no such question', LINUX, {}, undefined]
	])('has its doubts about %s', async (_, text, functions, what) => {
		agent(text);
		browser(functions);
		expect(await doubt()).toBe(what);
	});
});

it('tells the certificate from everything else, because browsers give one error for the rest', () => {
	const refused = (name: string, message = 'The operation either timed out or was not allowed.') =>
		explainPasskey(new DOMException(message, name), 'Try again.');
	expect(refused('NotAllowedError')).toBe('Try again.');
	expect(refused('AbortError')).toBe('Try again.');
	expect(refused('InvalidStateError')).toBe('There is a passkey of yours on this device already.');
	expect(refused('NotAllowedError', 'WebAuthn is not supported on sites with TLS certificate errors.')).toBe(
		"Your browser doesn't trust this page's certificate. Passkeys work once that's fixed."
	);
});

describe('what the browser is told after one was removed', () => {
	const user = { id: 'usr_priya' };
	const key = (credential: string, works = true) => ({ credential, works }) as Passkey;
	const signal = vi.fn((_: { userId: string }) => Promise.resolve());
	beforeEach(() => browser({ signalAllAcceptedCredentials: signal }));

	it('names the ones that are left for this address', async () => {
		localStorage.setItem('firstline-passkey', 'used');
		await tellBrowser(location.origin, user, [key('+/+/'), key('b2xk', false)]);
		expect(signal).toHaveBeenCalledExactlyOnceWith({
			...{ rpId: 'localhost', userId: 'dXNyX3ByaXlh', allAcceptedCredentialIds: ['-_-_'] }
		});
		expect(usedHere()).toBe(true);
	});

	it('forgets that there was one with the last of them', async () => {
		localStorage.setItem('firstline-passkey', 'used');
		await tellBrowser(location.origin, user, [key('b2xk', false)]);
		expect(usedHere()).toBe(false);
	});

	it('is nothing at another address, where it would delete the wrong ones', async () => {
		localStorage.setItem('firstline-passkey', 'used');
		await tellBrowser('https://firstline.example.com', user, []);
		expect(signal).not.toHaveBeenCalled();
		expect(usedHere()).toBe(true);
	});

	it('does no harm where the browser has no such function, or refuses', async () => {
		browser();
		await tellBrowser(location.origin, user, []);
		browser({ signalAllAcceptedCredentials: () => Promise.reject(new Error('no')) });
		await tellBrowser(location.origin, user, []);
	});
});

it('suggests a passkey on this computer once, and only where it can have one', async () => {
	browser({ isUserVerifyingPlatformAuthenticatorAvailable: async () => false });
	expect(await suggestOneHere()).toBe(false);
	browser({ isUserVerifyingPlatformAuthenticatorAvailable: async () => true });
	expect(await suggestOneHere()).toBe(true);
	expect(await suggestOneHere()).toBe(false);
	expect(usedHere()).toBe(true);
});
