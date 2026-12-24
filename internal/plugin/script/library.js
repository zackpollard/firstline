// What a plugin's code finds beside the language: api.Globals, and nothing else. It's strict about
// everything it's given, because a typo that does nothing is found by nobody.
(function (native, about) {
	'use strict';
	const { parse, stringify } = JSON;
	const { settings, unread, state, names, now, rows, file } = parse(about);

	const isText = (v) => typeof v === 'string';
	const plainObject = (v) => typeof v === 'object' && v !== null && [Object.prototype, null].includes(Object.getPrototypeOf(v));
	const isObject = (v) => typeof v === 'object' && v !== null && !Array.isArray(v);
	const oneOf = (v, known, what) => {
		if (!known.includes(v)) throw new TypeError(`${what} doesn't know ${stringify(v) ?? typeof v}. It takes ${known.join(', ')}`);
		return v;
	};
	const only = (o, known, what) => {
		if (!isObject(o)) throw new TypeError(`${what} takes an object`);
		for (const k of Object.keys(o)) oneOf(k, known, what);
		return o;
	};
	// Text or bytes, and nothing that only looks like it. A key that's undefined would sign without a word.
	const bytes = (v, what) => {
		if (isText(v)) return native.encode(v);
		if (v instanceof Uint8Array) return v;
		throw new TypeError(`${what} has to be text or a Uint8Array`);
	};
	const wholeNumber = (v, least, most, what) => {
		if (!(Number.isInteger(v) && v >= least && v <= most)) throw new TypeError(`${what} has to be a whole number from ${least} to ${most}`);
		return v;
	};
	// Authors put a try around a request because the service may not answer. A mistake in the request
	// itself mustn't get lost there, so it ends the call.
	const must = (check) => {
		try {
			return check();
		} catch (e) {
			return native.end(isText(e?.message) ? e.message : shown(e));
		}
	};

	class Problem extends Error {
		#said;
		constructor(text, options = {}) {
			if (!isText(text) || text === '') throw new TypeError('problem: it needs a text');
			super(text);
			only(options, names.problem, 'problem');
			const { kind = 'other', field, code, after } = options;
			oneOf(kind, names.kinds, 'problem: kind');
			// Each of these would do nothing with another kind, and the kind nothing without it.
			if ((kind === 'invalid') !== (field !== undefined)) throw new TypeError('problem: the kind invalid and field, the setting that\'s wrong, belong together');
			if ((kind === 'status') !== (code !== undefined)) throw new TypeError('problem: the kind status and code, the status of the answer, belong together');
			if (after !== undefined && kind !== 'status') throw new TypeError('problem: after belongs to the kind status');
			if (field !== undefined && !(isText(field) && field !== '')) throw new TypeError('problem: field has to be the name of a setting');
			if (code !== undefined) wholeNumber(code, 100, 999, 'problem: code');
			if (after !== undefined && !(Number.isFinite(after) && after >= 0)) throw new TypeError('problem: after has to be a number of seconds');
			this.name = 'Problem';
			Object.assign(this, { kind, field, code, after });
			this.#said = { kind, field, text, code, after: after === undefined ? undefined : Math.min(Math.ceil(after), 86400) };
		}
		// ours makes one that the code didn't throw itself, which tells whether a page was refused.
		static ours({ text, kind, field, code, after }) {
			const p = new Problem(text);
			Object.assign(p, { kind, field, code, after });
			p.#said = { kind, field, text, code, after, ours: true };
			return p;
		}
		static read(v) {
			return isObject(v) && #said in v ? v.#said : undefined;
		}
	}
	// The code can use it, and not what's only for the library.
	const { ours, read } = Problem;
	delete Problem.ours;
	delete Problem.read;

	class Response {
		#answer;
		#body;
		constructor(answer, body) {
			this.#answer = answer;
			this.#body = body;
			this.status = answer.status;
			this.ok = answer.status >= 200 && answer.status < 300;
			const headers = new Map(Object.entries(answer.headers ?? {}));
			this.headers = Object.freeze({
				get: (name) => headers.get(String(name).toLowerCase()) ?? null,
				has: (name) => headers.has(String(name).toLowerCase()),
				getSetCookie: () => [...(answer.cookies ?? [])]
			});
			Object.freeze(this);
		}
		text() {
			return native.decode(this.#body, false);
		}
		json() {
			try {
				return parse(this.text());
			} catch {
				throw ours({ text: "its answer isn't JSON", kind: 'uncertain' });
			}
		}
		bytes() {
			return this.#body.slice();
		}
		expect(say = {}) {
			must(() => {
				if (!isObject(say)) throw new TypeError('expect takes an object');
				for (const [k, v] of Object.entries(say)) {
					if (k !== 'other' && !/^[1-9]\d\d$/.test(k)) throw new TypeError(`expect doesn't know ${stringify(k)}. It takes statuses such as 401, and other`);
					if (!isText(v)) throw new TypeError(`expect: the text for ${k} has to be text`);
				}
			});
			if (this.ok) return this;
			const text = say[this.status] || say.other || `it answered with status ${this.status}`;
			throw ours({ text, kind: 'status', code: this.status, after: this.#answer.after });
		}
	}

	// What an answer has to hold is compared value by value. A list has too many ways to be nearly the same.
	const wanted = (v, at) => {
		if (v === null || isText(v) || typeof v === 'boolean' || Number.isFinite(v)) return v;
		if (!plainObject(v)) throw new TypeError(`fetch: ${at} has to be text, a number, true, false, null or an object of them`);
		for (const k of Object.keys(v)) wanted(v[k], `${at}.${k}`);
		return v;
	};
	const deliver = (v) => {
		if (v === 'status') return {};
		if (!isObject(v)) throw new TypeError('fetch: delivers says what a yes looks like. It takes "status", or { json: { ok: true } } with what the answer has to hold');
		only(v, ['json'], 'fetch: delivers');
		if (!plainObject(v.json) || Object.keys(v.json).length === 0) throw new TypeError('fetch: delivers.json has to say what the answer holds');
		return { json: wanted(v.json, 'delivers.json') };
	};

	class File {
		#path;
		constructor(path) {
			this.#path = path;
		}
		static path(v) {
			return isObject(v) && #path in v ? v.#path : undefined;
		}
	}

	const request = (url, options = {}) => {
		if (!isText(url)) throw new TypeError('fetch: the address has to be text');
		only(options, names.fetch, 'fetch');
		const { headers = {}, body, delivers } = options;
		if (!isObject(headers)) throw new TypeError('fetch: headers has to be an object');
		for (const [k, v] of Object.entries(headers)) if (!isText(v)) throw new TypeError(`fetch: the header ${stringify(k)} has to be text`);
		const http = { method: oneOf(options.method ?? (body === undefined ? 'GET' : 'POST'), names.methods, 'fetch: method'), url, headers };
		if (delivers !== undefined) http.delivers = deliver(delivers);
		const path = File.path(body);
		let raw;
		if (path !== undefined) http.file = path;
		else if (body !== undefined) raw = bytes(body, 'fetch: the body');
		return [stringify({ http }), raw];
	};
	const fetch = (...a) => {
		const [said, got] = native.ask('fetch', ...must(() => request(...a)));
		const answer = parse(said);
		if (answer.problem) throw ours(answer.problem);
		return new Response(answer, got);
	};

	const form = (fields) => {
		if (!isObject(fields)) throw new TypeError('form takes an object');
		const out = [];
		for (const [name, value] of Object.entries(fields)) {
			for (const v of Array.isArray(value) ? value : [value]) {
				if (v === undefined) continue;
				if (!['string', 'number', 'boolean'].includes(typeof v)) throw new TypeError(`form: ${stringify(name)} has to be text, a number, true, false or a list of them`);
				out.push(`${native.escape(name)}=${native.escape(String(v))}`);
			}
		}
		return out.join('&');
	};

	const { hashes, ciphers, signatures } = names;
	const crypto = {
		hash: (name, data) => native.hash(oneOf(name, hashes, 'hash'), bytes(data, 'hash: the data')),
		hmac: (name, key, data) => native.hmac(oneOf(name, hashes, 'hmac'), bytes(key, 'hmac: the key'), bytes(data, 'hmac: the data')),
		encrypt: (name, key, iv, data) => native.encrypt(oneOf(name, ciphers, 'encrypt'), bytes(key, 'encrypt: the key'), bytes(iv, 'encrypt: the iv'), bytes(data, 'encrypt: the data')),
		decrypt: (name, key, iv, data) => native.decrypt(oneOf(name, ciphers, 'decrypt'), bytes(key, 'decrypt: the key'), bytes(iv, 'decrypt: the iv'), bytes(data, 'decrypt: the data')),
		sign: (name, pem, data) => native.sign(oneOf(name, signatures, 'sign'), bytes(pem, 'sign: the key'), bytes(data, 'sign: the data')),
		random: (n) => native.random(wholeNumber(n, 1, 65536, 'random: how many bytes')),
		getRandomValues: (into) => {
			if (!(into instanceof Uint8Array)) throw new TypeError('getRandomValues takes a Uint8Array');
			if (into.length > 0) into.set(crypto.random(into.length));
			return into;
		}
	};

	class TextEncoder {
		get encoding() {
			return 'utf-8';
		}
		encode(text = '') {
			return native.encode(String(text));
		}
	}
	class TextDecoder {
		#fatal;
		constructor(name = 'utf-8', options = {}) {
			if (!['utf-8', 'utf8'].includes(String(name).toLowerCase())) throw new RangeError('TextDecoder only knows utf-8');
			only(options, ['fatal'], 'TextDecoder');
			this.#fatal = Boolean(options.fatal);
		}
		get encoding() {
			return 'utf-8';
		}
		get fatal() {
			return this.#fatal;
		}
		decode(data) {
			return data === undefined ? '' : native.decode(bytes(data instanceof ArrayBuffer ? new Uint8Array(data) : data, 'decode: the data'), this.#fatal);
		}
	}

	const btoa = (text) => {
		const s = String(text);
		const b = new Uint8Array(s.length);
		for (let i = 0; i < s.length; i++) {
			const c = s.charCodeAt(i);
			if (c > 255) throw new TypeError('btoa takes characters of one byte. For any text use new TextEncoder().encode(text).toBase64()');
			b[i] = c;
		}
		return b.toBase64();
	};
	const atob = (base64) => {
		let b;
		try {
			b = Uint8Array.fromBase64(String(base64));
		} catch {
			throw new TypeError("atob: that isn't Base64");
		}
		let out = '';
		for (let i = 0; i < b.length; i += 4096) out += String.fromCharCode(...b.subarray(i, i + 4096));
		return out;
	};

	const shown = (v) => {
		if (isText(v)) return v;
		if (v instanceof Error) return String(v.stack);
		if (typeof v === 'object' && v !== null) return stringify(v) ?? String(v);
		return String(v);
	};
	const console = { log: (...values) => native.log(values.map(shown).join(' ')) };

	// The engine has one name that isn't in the language, and nobody may get used to it.
	delete globalThis.GoError;

	// There are no languages and no time zones here. Leaving them out quietly would give a wrong text.
	const noLanguage = (prototype, name, takes) => {
		const real = prototype[name];
		Object.defineProperty(prototype, name, {
			configurable: true,
			writable: true,
			value(...a) {
				if (a.length > takes && a.slice(takes).some((v) => v !== undefined)) throw new TypeError(`${name}: there are no languages and no time zones here. Everything is in UTC`);
				return real.apply(this, a);
			}
		});
	};
	for (const name of ['toLocaleString', 'toLocaleDateString', 'toLocaleTimeString']) noLanguage(Date.prototype, name, 0);
	for (const { prototype } of [Number, BigInt, Array]) noLanguage(prototype, 'toLocaleString', 0);
	for (const name of ['toLocaleUpperCase', 'toLocaleLowerCase']) noLanguage(String.prototype, name, 0);
	noLanguage(String.prototype, 'localeCompare', 1);

	if (now !== undefined) {
		const real = Date;
		const at = real.parse(now);
		globalThis.Date = class Date extends real {
			constructor(...a) {
				super(...(a.length === 0 ? [at] : a));
			}
			static now() {
				return at;
			}
		};
	}

	const given = {};
	for (const [name, value] of Object.entries(settings)) given[name] = value === null ? undefined : value;
	const context = {
		settings: new Proxy(Object.freeze(given), {
			get(of, name) {
				// These are asked for by JSON.stringify and await, and by nobody's typo.
				if (typeof name === 'symbol' || Object.hasOwn(of, name) || name === 'toJSON' || name === 'then') return Object.hasOwn(of, name) ? of[name] : undefined;
				if (unread.includes(name)) throw new TypeError(`settings: the code isn't given "${name}". network says where Firstline adds it, and with "read: true" the code gets it`);
				throw new TypeError(`settings: there's no field "${name}"`);
			}
		})
	};
	if (state !== undefined) context.state = state;

	// State and answers go through JSON, so whatever JSON would change without a word is a mistake at
	// once: a Map becomes {} there, and so does a promise that nobody waited for. Only a key that's
	// undefined is the same as none. lost returns the first such value and where it is.
	const lost = (v, dates) => {
		if (v === null || isText(v) || typeof v === 'boolean' || Number.isFinite(v)) return;
		if (Array.isArray(v)) {
			for (let i = 0; i < v.length; i++) {
				const l = lost(v[i], dates);
				if (l) return { at: `[${i}]${l.at}`, v: l.v };
			}
			return;
		}
		if (plainObject(v)) {
			for (const k of Object.keys(v)) {
				if (v[k] === undefined) continue;
				const l = lost(v[k], dates);
				if (l) return { at: `.${k}${l.at}`, v: l.v };
			}
			return;
		}
		if (dates && v instanceof Date && !Number.isNaN(v.getTime())) return;
		return { at: '', v };
	};
	const named = (v) => {
		if (v instanceof Promise) return 'a promise. Wait for it with await, and for several with await Promise.all(…)';
		if (read(v)) return 'a problem. Throw it';
		if (v instanceof Response) return 'the answer to a request. Use its json() or text()';
		if (v instanceof Date) return 'a Date';
		if (typeof v === 'object') return `of the class ${v.constructor?.name}`;
		return typeof v === 'function' ? 'a function' : String(v);
	};
	const plain = 'It can be text, a number, true, false, null, or a list or plain object of these';

	const globals = { fetch, problem: (text, options) => new Problem(text, options), Problem, form, crypto, btoa, atob, TextEncoder, TextDecoder, console };
	if (rows) {
		const query = (table, columns, options = {}) => {
			if (!isText(table)) throw new TypeError('rows: the table has to be text');
			if (!Array.isArray(columns) || columns.length === 0 || !columns.every(isText)) throw new TypeError('rows: the columns have to be a list of names');
			only(options, ['after', 'limit'], 'rows');
			const { after, limit } = options;
			if (after !== undefined) wholeNumber(after, 0, Number.MAX_SAFE_INTEGER, 'rows: after');
			if (limit !== undefined) wholeNumber(limit, 1, 1e6, 'rows: limit');
			return stringify({ rows: { table, columns, after, limit } });
		};
		globals.rows = (...a) => {
			const [said, got] = native.ask('rows', must(() => query(...a)));
			const { problem } = parse(said);
			if (problem) throw ours(problem);
			return parse(native.decode(got, true));
		};
	}
	if (file) {
		globals.file = (path) => must(() => {
			if (!isText(path) || path === '') throw new TypeError('file: the path has to be text');
			return new File(path);
		});
	}

	return {
		globals,
		context,
		// told turns what was thrown into a problem, or into the text of a crash.
		told: (v) => {
			const problem = read(v);
			if (problem) return stringify({ problem });
			const crash = v instanceof Error && isText(v.stack) ? v.stack : `it threw ${shown(v)}`;
			return stringify({ crash: crash.replace("has no member 'then'", "$&. fetch waits for the answer by itself, so what comes after it goes on the next line") });
		},
		// returned is an answer as JSON.
		returned: (v, fn) => {
			const text = stringify(v);
			const l = lost(v, true);
			if (l) throw new TypeError(`${fn} returned something that JSON doesn't have. ${l.at ? `${l.at.replace(/^\./, '')} in it` : 'It'} is ${named(l.v)}`);
			return text;
		},
		kept: () => {
			if (context.state === undefined || context.state === null) return '{}';
			if (!plainObject(context.state)) throw new TypeError('state has to be an object');
			const l = lost(context.state, false);
			if (l) throw new TypeError(`state${l.at} can't be kept, because it's ${named(l.v)}. ${plain}`);
			return stringify(context.state);
		}
	};
});
