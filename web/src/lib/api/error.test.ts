import { describe, expect, it } from 'vitest';
import { ApiError } from './error.ts';

const problem = (status: number, body: object) =>
	ApiError.from(new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/problem+json' } }));

describe('ApiError', () => {
	it('puts field errors on their fields, in plain words', async () => {
		const error = await problem(422, {
			detail: 'validation failed',
			errors: [
				{ location: 'body.name', message: 'expected length >= 1' },
				{ location: 'body.steps[0].waitMinutes', message: 'expected number >= 1' }
			]
		});
		expect(error.fields).toEqual({ name: 'Fill this in.', 'steps[0].waitMinutes': 'Enter 1 or more.' });
		expect(error.message).toBe('2 things need fixing first.');
	});

	it('puts a missing property on the field it names', async () => {
		const error = await problem(422, {
			errors: [{ location: 'body', message: 'expected required property email to be present' }]
		});
		expect(error.fields).toEqual({ email: 'Fill this in.' });
	});

	it('keeps the index when the body is a list', async () => {
		const error = await problem(422, { errors: [{ location: 'body[2].name', message: 'expected length >= 1' }] });
		expect(error.fields).toEqual({ '[2].name': 'Fill this in.' });
	});

	it('uses the only field error as the message', async () => {
		const error = await problem(422, {
			detail: 'slug: is already used',
			errors: [{ location: 'body.slug', message: 'is already used' }]
		});
		expect(error.message).toBe('This is already used.');
	});

	it("says what a message is about when it goes on from the field's name", async () => {
		const message = "isn't the setup token. It's in the server's log, unless FIRSTLINE_SETUP_TOKEN sets it.";
		const error = await problem(422, { detail: `token: ${message}`, errors: [{ location: 'body.token', message }] });
		expect(error.fields['token']).toBe(
			"This isn't the setup token. It's in the server's log, unless FIRSTLINE_SETUP_TOKEN sets it."
		);
	});

	it('leaves the place in a file as it is written there', async () => {
		const said = "licence: Firstline doesn't know this key.\ncontent.requests[0].url: a secret can't be part of an address";
		const error = await problem(422, { errors: [{ location: 'body.file', message: said }] });
		expect(error.fields['file']).toBe(said);
	});

	it('turns the detail into a sentence', async () => {
		expect((await problem(409, { detail: 'this comes from your config files, so change it there' })).message).toBe(
			'This comes from your config files, so change it there.'
		);
	});

	it('explains replies that came from a proxy', async () => {
		const error = await ApiError.from(new Response('<html>', { status: 502, headers: { 'content-type': 'text/html' } }));
		expect(error.message).toBe("Firstline isn't answering. It may be restarting.");
	});

	it('survives JSON that is cut off', async () => {
		const error = await ApiError.from(
			new Response('{"detail":', { status: 500, headers: { 'content-type': 'application/json' } })
		);
		expect(error.message).toBe('The server answered with an error (500).');
	});
});
