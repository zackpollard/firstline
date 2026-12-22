import { describe, expect, it, vi } from 'vitest';

/** Providers that nobody registered: one with everything optional left out, and engines that differ. */
vi.mock('./integrations.json', () => {
	const provider = (kind: string, more: object = {}) => ({
		...{ kind, name: kind, description: '', capabilities: [], fields: [], display: {} },
		...more
	});
	const signIn = (secret: string) => ({ signIn: { help: '', key: { secret, label: '', help: '' } } });
	return {
		default: {
			sources: [provider('bell'), provider('any', { capabilities: ['mapping'], name: 'Something else' })],
			channels: [provider('siren')],
			targets: [
				provider('shelf'),
				provider('vault', {
					capabilities: ['credential'],
					fields: [{ name: 'secretName', label: 'Stored secret', type: 'text', required: false }],
					display: { credential: { label: 'Login', fields: [{ name: 'user' }, { name: 'password' }] } }
				})
			],
			engines: [provider('one', { display: signIn('one_key') }), provider('two')],
			stores: []
		}
	};
});
const { choices, missing, nameOf, spoken } = await import('./catalog.ts');
const { setupFor, usualName } = await import('./setup.ts');
const { credentialOf, credentialSecret, destination, engineSecrets, secretUses, targetBody, targetFields, targetKinds } =
	await import('#lib/people/publishing.ts');

describe('providers that the console was not written for', () => {
	it('need nothing but a name', () => {
		expect(choices('channels')).toEqual([{ value: 'siren', label: 'siren', help: '' }]);
		expect(setupFor('bell', 'https://firstline.example/ingest/fli_abc').steps[0]!.code!.text).toContain('fli_abc');
		expect([usualName('bell'), usualName('any'), spoken('two')]).toEqual(['bell', '', 'two']);
		expect(targetKinds.map((k) => k.value)).toEqual(['shelf', 'vault']);
		const shelf = { id: 'a', kind: 'shelf' as never, enabled: true, bucket: 'left over' };
		expect([targetFields('shelf'), credentialOf('shelf'), destination(shelf)]).toEqual([[], undefined, '']);
		expect(targetBody(shelf).bucket).toBe('');
	});

	it('are signed in to with what they ask for', () => {
		const fields = credentialOf('vault')!.fields;
		expect(credentialSecret(fields, { user: ' me ', password: 'x' })).toBe('{"user":"me","password":"x"}');
		expect(credentialSecret(fields.slice(0, 1), { user: ' me ' })).toBe('me');
		expect(targetFields('vault')).toEqual([]);
		const vault = { id: 'v', kind: 'vault' as never, enabled: true, secretName: 'login' };
		const uses = secretUses({ publish: { targets: [vault] } } as never);
		expect([...uses.keys()]).toEqual(['one_key', 'login']);
		expect([...engineSecrets]).toEqual(['one_key']);
	});

	it('are named when this version does not have them', () => {
		expect(missing('sources', 'bell')).toBeUndefined();
		expect(missing('engines', 'gone')).toBe('This version of Firstline has no engine called “gone”.');
		expect(nameOf('targets', 'gone')).toBe('gone');
		const gone = { id: 'g', kind: 'gone' as never, enabled: true, bucket: 'b', path: 'p', secretName: 's' };
		expect(targetBody(gone)).toMatchObject({ bucket: 'b', path: 'p', secretName: 's' });
		expect([targetFields('gone'), credentialOf('gone'), destination(gone)]).toEqual([[], undefined, '']);
	});
});
