import { cleanup, render } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import { fakePasskeys } from '../../test-helpers.ts';
import PasskeyPlace from './PasskeyPlace.svelte';

afterEach(cleanup);

/** What it says to somebody at one address, when passkeys work at another, or nowhere if that's empty. */
function said(at: string, works: string) {
	const { origin, protocol, hostname, href } = new URL(at);
	vi.stubGlobal('location', { origin, protocol, hostname, href, pathname: '/app/me', search: '', hash: '#passkeys' });
	const device = fakePasskeys();
	const { container } = render(PasskeyPlace, { address: works });
	device.stop();
	vi.unstubAllGlobals();
	return { text: container.textContent.replace(/\s+/g, ' ').trim(), link: container.querySelector('a')?.getAttribute('href') };
}

const HERE = 'https://firstline.example.com';
const needs = /^Passkeys need an https address with a name, such as https:\/\/firstline\.example\.com\. You're at /;

it('says nothing where they work', () => {
	for (const at of [HERE, 'http://localhost:8080', 'https://firstline.lan']) expect(said(at, at).text).toBe('');
});

it('leads to the same page at the address where they work', () => {
	for (const at of ['https://192.0.2.10', 'http://firstline.example.com', 'https://other.example.com', `${HERE}:8443`])
		expect(said(at, HERE)).toEqual({ text: `Passkeys only work at ${HERE}.`, link: `${HERE}/app/me#passkeys` });
});

it('says what an address needs when the setting is no better', () => {
	for (const [at, works] of [
		['http://firstline.lan', ''],
		['https://192.0.2.10', ''],
		['https://[2001:db8::1]', ''],
		['http://192.0.2.10:8080', 'http://localhost:8080'],
		['http://127.0.0.1:8080', 'http://localhost:8080']
	] as const) {
		const { text } = said(at, works);
		expect(text).toMatch(needs);
		expect(text).toContain(`You're at ${at}.`);
	}
});

it('says that only the setting is wrong when the address is fine', () => {
	for (const works of ['', 'http://localhost:8080'])
		expect(said(HERE, works).text).toBe(
			`Passkeys work once FIRSTLINE_PUBLIC_URL is set to ${HERE}, where you are now. What passkeys need`
		);
});
