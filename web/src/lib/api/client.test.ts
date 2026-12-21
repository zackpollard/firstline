import { afterEach, expect, it, vi } from 'vitest';
import { api, call, ifMatch, versioned, newSession, whenSignedOut } from './client.ts';

const signedOut = vi.fn();
whenSignedOut(signedOut);
afterEach(() => signedOut.mockReset());

const refusal = () =>
	Response.json({ detail: 'sign in first' }, { status: 401, headers: { 'content-type': 'application/problem+json' } });

it('reports the end of the session', async () => {
	vi.stubGlobal('fetch', () => Promise.resolve(refusal()));
	await expect(call(api.GET('/api/v1/users'))).rejects.toMatchObject({ status: 401, message: 'Sign in first.' });
	expect(signedOut).toHaveBeenCalledOnce();
});

it('ignores a late answer to a request from before signing in again', async () => {
	let answer = (_: Response) => {};
	vi.stubGlobal('fetch', () => new Promise<Response>((resolve) => (answer = resolve)));
	const late = call(api.GET('/api/v1/users'));
	await vi.waitFor(() => expect(answer.length).toBe(1));
	newSession();
	answer(refusal());
	await expect(late).rejects.toMatchObject({ status: 401 });
	expect(signedOut).not.toHaveBeenCalled();
});

it('leaves a wrong password to the login form', async () => {
	vi.stubGlobal('fetch', () => Promise.resolve(refusal()));
	await expect(call(api.POST('/api/v1/auth/login', { body: { email: 'a', password: 'b' } }))).rejects.toMatchObject({
		status: 401
	});
	expect(signedOut).not.toHaveBeenCalled();
});

it('says in words that the server is out of reach', async () => {
	vi.stubGlobal('fetch', () => Promise.reject(new TypeError('Failed to fetch')));
	await expect(call(api.GET('/api/v1/users'))).rejects.toMatchObject({
		status: 0,
		message: expect.stringContaining("Can't reach Firstline")
	});
});

it('takes the version of a list from its tag, whatever a proxy made of that', async () => {
	const hash = 'ab'.repeat(32);
	for (const tag of [`"${hash}"`, `W/"${hash}"`, `"${hash}-gzip"`]) {
		vi.stubGlobal('fetch', () => Promise.resolve(Response.json([], { headers: { etag: tag } })));
		const { list, version } = await versioned(api.GET('/api/v1/policy/rules'));
		expect(list).toEqual([]);
		expect(ifMatch(version)).toEqual({ 'If-Match': `"${hash}"` });
	}
	vi.stubGlobal('fetch', () => Promise.resolve(Response.json([])));
	expect((await versioned(api.GET('/api/v1/policy/rules'))).version).toBe('');
	expect(() => ifMatch('')).toThrow(/removes the ETag header/);
});
