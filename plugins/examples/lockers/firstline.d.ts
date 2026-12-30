// What a plugin's code can use, for your editor. Firstline makes this file and doesn't read it.
// It's a part of Firstline: https://github.com/zackpollard/firstline, AGPL-3.0.

/** Reads secrets from a place where people keep them. Each call has 10 seconds. Any function can be async too. */
interface SecretStore {
  /** For "Test login". It throws if the settings don't work. At least one of its requests has to get a 2xx. */
  check(context: Context): void | Promise<void>;
  /** Returns what there is to choose from, without any value. It returns: An empty list is fine. */
  list(context: Context): StoreKey[] | Promise<StoreKey[]>;
  /** Returns the value of one secret. The input: The key, which matches the pattern in the plugin's file. It returns: The value. "" means that the store has none or doesn't show it. For bytes that aren't text, throw a problem. */
  fetch(context: Context, input: string): string | Promise<string>;
}

type Hash = "sha256" | "sha512" | "sha1";

type Cipher = "aes-gcm" | "aes-cbc";

type Signature = "RS256" | "ES256";

/** A text stands for its bytes in UTF-8. Anything else is a mistake, undefined too. */
type Bytes = string | Uint8Array;

interface Context {
  /** What somebody entered: text, a number, or true and false, by the type of the field. An empty one is undefined. A name that no field has throws, and so does a secret without `read: true`. It can't be changed. */
  settings: any;
  /** What the code put into it earlier, for a sign-in token. It can be old or empty at any call. Change the object itself, as in `state.token = …`: another one in a variable of the same name is lost. Plain JSON, up to 64 KB. A source has none. */
  state?: Record<string, any>;
}

interface StoreKey {
  /** What somebody enters for the secret, or how the keys in a folder begin. */
  key: string;
  /** What people call it, if the key doesn't say that. */
  name?: string;
}

interface FetchOptions {
  /** POST with a body and GET without one, if it's left out. */
  method?: "GET" | "HEAD" | "POST" | "PUT" | "PATCH" | "DELETE";
  /** Up to 100. Firstline adds the ones from the plugin's file. */
  headers?: Record<string, string>;
  /** Up to 2 MB. */
  body?: string | Uint8Array;
}

interface ProblemOptions {
  /** other, if it's left out. */
  kind?: "invalid" | "refused" | "expired" | "uncertain" | "status" | "no_thread" | "other";
  /** The setting that's wrong. The kind invalid needs it, and no other has one. */
  field?: string;
  /** The status of the answer. The kind status needs it, and no other has one. */
  code?: number;
  /** For the kind status: how long to wait, up to a day. In seconds. */
  after?: number;
}

interface Response {
  status: number;
  /** Whether the status is a 2xx. */
  ok: boolean;
  /** A name can be in any case. get joins what comes more than once, and getSetCookie has the cookies one by one. */
  headers: { get(name: string): string | null, has(name: string): boolean, getSetCookie(): string[] };
  text: () => string;
  /** Throws a problem of the kind uncertain if it isn't JSON. */
  json: () => any;
  bytes: () => Uint8Array;
  /** Throws a problem of the kind status for anything but a 2xx, with the text for that status: { 401: "…", other: "…" }. */
  expect: (say?: Record<string, string>) => Response;
}

/** What problem() returns, and what fetch and expect throw. */
declare class Problem extends Error {
  /** The text. */
  message: string;
  /** Out of fetch come private (the address is in a network that this plugin can't reach), timeout, unreachable and too_large, and invalid with the field if a setting can't be sent. */
  kind: "invalid" | "refused" | "expired" | "uncertain" | "status" | "no_thread" | "other" | "private" | "timeout" | "unreachable" | "too_large";
  /** For invalid: the setting that's wrong. */
  field?: string;
  /** For status: the status of the answer. */
  code?: number;
  /** For status: how long the service wants to be left alone, if it said that. In seconds. */
  after?: number;
}

/** As in a browser. */
declare class TextEncoder {
  /** utf-8 */
  encoding: string;
  encode: (text?: string) => Uint8Array;
}

/** As in a browser, for UTF-8 only. */
declare class TextDecoder {
  /** With fatal it throws for bytes that aren't UTF-8. Otherwise they become a question mark in a diamond. */
  constructor(name?: string, options?: { fatal?: boolean });
  /** utf-8 */
  encoding: string;
  fatal: boolean;
  decode: (data?: Uint8Array | ArrayBuffer) => string;
}

interface Uint8Array<TArrayBuffer extends ArrayBufferLike> {
  /** This and the next one are as in the standard. */
  toHex: () => string;
  toBase64: (options?: { alphabet?: "base64" | "base64url", omitPadding?: boolean }) => string;
}

/** Sends a request to an address that the plugin's file lists under network, and waits for the answer. Up to 100 for each call, with 10 seconds each. It doesn't follow a redirect. If there's no answer it throws a problem. A mistake, such as an address that isn't listed or an unknown option, ends the call, and no catch sees that. */
declare const fetch: (url: string, options?: FetchOptions) => Response;

/** Something to say, to be thrown. Anything else that's thrown counts as a mistake in the code. */
declare const problem: (text: string, options?: ProblemOptions) => Problem;

/** The body of a form. A list gives its name several times, and undefined is left out. */
declare const form: (fields: Record<string, string | number | boolean | (string | number | boolean)[] | undefined>) => string;

declare const crypto: {
  hash: (name: Hash, data: Bytes) => Uint8Array;
  hmac: (name: Hash, key: Bytes, data: Bytes) => Uint8Array;
  /** aes-gcm puts its tag at the end, and aes-cbc has the padding of PKCS 7. */
  encrypt: (name: Cipher, key: Bytes, iv: Bytes, data: Bytes) => Uint8Array;
  decrypt: (name: Cipher, key: Bytes, iv: Bytes, data: Bytes) => Uint8Array;
  /** A signature as a JWT has it. For ES256 that's r and s. */
  sign: (name: Signature, pem: Bytes, data: Bytes) => Uint8Array;
  /** Up to 65,536 of them. */
  random: (bytes: number) => Uint8Array;
  getRandomValues: (into: Uint8Array) => Uint8Array;
}

/** As in a browser. */
declare const btoa: (text: string) => string;

/** As in a browser. */
declare const atob: (base64: string) => string;

interface Uint8ArrayConstructor {
  /** As in the standard. */
  fromHex: (hex: string) => Uint8Array;
  /** As in the standard. */
  fromBase64: (base64: string, options?: { alphabet?: "base64" | "base64url" }) => Uint8Array;
}

declare const console: {
  /** Goes to the plugin's own page, which keeps the first 8 KB of each call. More than 64 KB ends up nowhere. */
  log: (...values: unknown[]) => void;
}
