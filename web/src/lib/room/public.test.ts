import { describe, expect, it } from 'vitest';
import type { Component, Incident } from '#lib/api/index.ts';
import { forbiddenPhrase, joinNames, onceResolved, onStatusPage, privateDetails, publicTitle } from './public.ts';

const components = [
	{ id: 'photos', name: 'Photos', public: true },
	{ id: 'files', name: 'Files', public: true },
	{ id: 'atlas', name: 'atlas', public: false }
] as Component[];
const incident = (parts: [string, 'none' | 'degraded' | 'outage'][], title = '') =>
	({ publicTitle: title, components: parts.map(([componentId, impact]) => ({ componentId, impact })) }) as Incident;

describe('publicTitle', () => {
	it('names only the public components', () => {
		expect(publicTitle(incident([['photos', 'outage']]), components)).toBe('Photos is unavailable');
		expect(
			publicTitle(
				incident([
					['atlas', 'outage'],
					['photos', 'degraded'],
					['files', 'degraded']
				]),
				components
			)
		).toBe('Photos and Files are having problems');
	});

	it('gives nothing away when every component is internal, and prefers a title someone wrote', () => {
		expect(publicTitle(incident([['atlas', 'outage']]), components)).toBe('Service problem');
		expect(publicTitle(incident([['photos', 'outage']], 'Uploads fail'), components)).toBe('Uploads fail');
	});

	it('says what it was once nothing is affected any more', () => {
		const over = (parts: [string, 'degraded' | 'outage'][]) =>
			({
				publicTitle: '',
				components: parts.map(([componentId, worstImpact]) => ({ componentId, impact: 'none', worstImpact }))
			}) as Incident;
		expect(publicTitle(over([['photos', 'outage']]), components)).toBe('Photos was unavailable');
		expect(
			publicTitle(
				over([
					['photos', 'degraded'],
					['files', 'degraded']
				]),
				components
			)
		).toBe('Photos and Files were having problems');
	});

	it('says how bad it got once it is resolved, not how it is now', () => {
		const part = (componentId: string, impact: string, worstImpact: string) => ({ componentId, impact, worstImpact });
		const open = {
			publicTitle: '',
			components: [part('photos', 'degraded', 'outage'), part('files', 'none', 'degraded'), part('atlas', 'outage', 'outage')]
		} as Incident;
		expect(publicTitle(open, components)).toBe('Photos is having problems');
		expect(publicTitle(onceResolved(open), components)).toBe('Photos and Files were unavailable');
		expect(publicTitle(onceResolved({ ...open, publicTitle: 'Uploads fail' }), components)).toBe('Uploads fail');
		expect(publicTitle(onceResolved(incident([['photos', 'outage']])), components)).toBe('Photos was unavailable');
	});

	it('shortens long lists', () => {
		expect(joinNames(['A', 'B', 'C', 'D'])).toBe('A, B, C and D');
		expect(joinNames(['A', 'B', 'C', 'D', 'E'])).toBe('A, B, C and 2 others');
	});
});

describe('forbiddenPhrase', () => {
	const never = ['Atlas', ' Blue Sky ', "Ada's shed"];
	const found = (text: string) => forbiddenPhrase(text, never);

	it.each([
		['We use ATLAS.', 'Atlas'],
		['a Blue   SKY event', 'Blue Sky'],
		['blue-sky and blue_sky', 'Blue Sky'],
		['At**la**s', 'Atlas'],
		['In Ada’s shed', "Ada's shed"]
	])('finds it as the server does: %s', (text, word) => expect(found(text)).toBe(word));

	it('only takes whole words, and nothing for an empty one', () => {
		expect(found('SuperAtlas Atlas2 éAtlas blue skylight box')).toBeUndefined();
		expect(forbiddenPhrase('Anything at all', [' ', ''])).toBeUndefined();
	});
});

it('leads to pages of a status page that lives under a path', () => {
	expect(onStatusPage('https://status.example.com/', 'incidents/5')).toBe('https://status.example.com/incidents/5');
	expect(onStatusPage('https://example.com/status', 'incidents/5')).toBe('https://example.com/status/incidents/5');
});

describe('privateDetails', () => {
	const details = { names: ['atlas', 'harbourlane.example', ' '], allowedHosts: ['status.example.org'] };

	it('finds addresses, hosts, paths, ports, keys and internal names', () => {
		expect(privateDetails('10.20.0.14 stopped', details)).toEqual(['the address 10.20.0.14']);
		expect(privateDetails('See nas.home.lan', details)).toEqual(['the host or file nas.home.lan']);
		expect(privateDetails('It filled /srv/photos/db.', details)).toEqual(['the path /srv/photos/db.']);
		expect(privateDetails('It listens on port 5432', details)).toEqual(['port 5432']);
		expect(privateDetails('password: hunter2', details)).toEqual(['something that looks like a password or key']);
		expect(privateDetails('Atlas ran out of space', details)).toEqual(['the internal name atlas']);
	});

	it('leaves ordinary writing alone', () => {
		expect(
			privateDetails("Photos is back. We're watching it, and it took 1.5 hours and/or less. Atlases are fine.", details)
		).toEqual([]);
		expect(privateDetails('Read more on https://status.example.org/history', details)).toEqual([]);
	});

	it('says each thing once', () => {
		expect(privateDetails('atlas, ATLAS and atlas', details)).toEqual(['the internal name atlas']);
	});
});
