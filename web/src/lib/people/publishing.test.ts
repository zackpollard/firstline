import { describe, expect, it, vi } from 'vitest';
import { destination, secretNameFor, targetBody } from './publishing.ts';

const s3 = { id: 'spare', kind: 's3' as const, bucket: 'pages', secretName: 'publish_spare', enabled: true };

describe('a place to publish to', () => {
	it('is sent with every field, so the server keeps nothing from before', () => {
		expect(targetBody({ ...s3, path: '/left/over', prefix: ' status ' })).toEqual({
			...{ id: 'spare', kind: 's3', enabled: true, path: '', endpoint: '', region: '', bucket: 'pages' },
			...{ prefix: 'status', repository: '', branch: '', secretName: 'publish_spare' }
		});
	});

	it('says where the copy goes', () => {
		expect(destination({ ...s3, endpoint: 'https://s3.example/', prefix: 'status' })).toBe('pages/status at s3.example');
		expect(destination({ id: 'g', kind: 'github', repository: 'me/status', enabled: true })).toBe('me/status, branch gh-pages');
		expect(destination({ id: 'd', kind: 'directory', enabled: true })).toBe('No folder set');
	});

	it('never stores new keys over a secret that something else may use', () => {
		expect(secretNameFor('new-one', [], [])).toBe('publish_new_one');
		expect(secretNameFor('new-one', [], ['publish_new_one', 'publish_new_one_2'])).toBe('publish_new_one_3');
		expect(secretNameFor('spare', [s3], ['publish_spare'])).toBe('publish_spare_2');
		// Not stored, but another target already counts on it.
		expect(secretNameFor('spare', [s3], [])).toBe('publish_spare_2');
		expect(secretNameFor('spare', [{ ...s3, secretName: 's3_keys' }], ['s3_keys'])).toBe('publish_spare');
	});
});
