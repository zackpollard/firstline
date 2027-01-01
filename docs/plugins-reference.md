# What a plugin's code can use

Every name and every limit. [Writing a plugin with code](plugins-code.md) says how it goes together.

This page is made from the tables that Firstline itself goes by, as is the `firstline.d.ts` in a new plugin. To change it, change `internal/plugin/api` and run `UPDATE=1 go test ./internal/plugin/author`.

What's listed here stays. Later releases add to it, and take nothing away.

## secretStore

Reads secrets from a place where people keep them. From Firstline 0.23 on. The code exports an object with these functions and no others. Each call has 10 seconds, waiting included.

| Function | Is given | Returns |  |
| --- | --- | --- | --- |
| `check` | `context` | nothing | For "Test login". It throws if the settings don't work. At least one of its requests has to get a 2xx. |
| `list` | `context` | `StoreKey[]` | Returns what there is to choose from, without any value. An empty list is fine. |
| `fetch` | `context`, `string` | `string` | Returns the value of one secret. The key, which matches the pattern in the plugin's file. The value. "" means that the store has none or doesn't show it. For bytes that aren't text, throw a problem. |

## What's there without importing it

Nothing else is. There's no `require` or `import`, no timers, no `URL` and no `process`.

| Name | Type |  |
| --- | --- | --- |
| `fetch` | `(url: string, options?: FetchOptions) => Response` | Sends a request to an address that the plugin's file lists under network, and waits for the answer. Up to 100 for each call, with 10 seconds each. It doesn't follow a redirect. If there's no answer it throws a problem. A mistake, such as an address that isn't listed or an unknown option, ends the call, and no catch sees that. |
| `problem` | `(text: string, options?: ProblemOptions) => Problem` | Something to say, to be thrown. Anything else that's thrown counts as a mistake in the code. |
| `Problem` | `class extends Error` | What problem() returns, and what fetch and expect throw. |
| `form` | `(fields: Record<string, string \| number \| boolean \| (string \| number \| boolean)[] \| undefined>) => string` | The body of a form. A list gives its name several times, and undefined is left out. |
| `crypto.hash` | `(name: Hash, data: Bytes) => Uint8Array` |  |
| `crypto.hmac` | `(name: Hash, key: Bytes, data: Bytes) => Uint8Array` |  |
| `crypto.encrypt` | `(name: Cipher, key: Bytes, iv: Bytes, data: Bytes) => Uint8Array` | aes-gcm puts its tag at the end, and aes-cbc has the padding of PKCS 7. |
| `crypto.decrypt` | `(name: Cipher, key: Bytes, iv: Bytes, data: Bytes) => Uint8Array` |  |
| `crypto.sign` | `(name: Signature, pem: Bytes, data: Bytes) => Uint8Array` | A signature as a JWT has it. For ES256 that's r and s. |
| `crypto.random` | `(bytes: number) => Uint8Array` | Up to 65,536 of them. |
| `crypto.getRandomValues` | `(into: Uint8Array) => Uint8Array` |  |
| `btoa` | `(text: string) => string` | As in a browser. |
| `atob` | `(base64: string) => string` | As in a browser. |
| `TextEncoder` | `class` | As in a browser. |
| `TextDecoder` | `class` | As in a browser, for UTF-8 only. |
| `Uint8Array.fromHex` | `(hex: string) => Uint8Array` | As in the standard. |
| `Uint8Array.fromBase64` | `(base64: string, options?: { alphabet?: "base64" \| "base64url" }) => Uint8Array` | As in the standard. |
| `console.log` | `(...values: unknown[]) => void` | Goes to the plugin's own page, which keeps the first 8 KB of each call. More than 64 KB ends up nowhere. |

## The objects

### Context

| Key | Type |  |  |
| --- | --- | --- | --- |
| `settings` | `any` | always there | What somebody entered: text, a number, or true and false, by the type of the field. An empty one is undefined. A name that no field has throws, and so does a secret without `read: true`. It can't be changed. |
| `state` | `Record<string, any>` |  | What the code put into it earlier, for a sign-in token. It can be old or empty at any call. Change the object itself, as in `state.token = …`: another one in a variable of the same name is lost. Plain JSON, up to 64 KB. A source has none. |

### StoreKey

| Key | Type |  |  |
| --- | --- | --- | --- |
| `key` | `string` | required | What somebody enters for the secret, or how the keys in a folder begin. |
| `name` | `string` |  | What people call it, if the key doesn't say that. |

### FetchOptions

| Key | Type |  |  |
| --- | --- | --- | --- |
| `method` | `"GET" \| "HEAD" \| "POST" \| "PUT" \| "PATCH" \| "DELETE"` |  | POST with a body and GET without one, if it's left out. |
| `headers` | `Record<string, string>` |  | Up to 100. Firstline adds the ones from the plugin's file. |
| `body` | `string \| Uint8Array` |  | Up to 2 MB. |

### ProblemOptions

| Key | Type |  |  |
| --- | --- | --- | --- |
| `kind` | `"invalid" \| "refused" \| "expired" \| "uncertain" \| "status" \| "no_thread" \| "other"` |  | other, if it's left out. |
| `field` | `string` |  | The setting that's wrong. The kind invalid needs it, and no other has one. |
| `code` | `number` |  | The status of the answer. The kind status needs it, and no other has one. |
| `after` | `number` |  | For the kind status: how long to wait, up to a day. In seconds. |

### Response

| Key | Type |  |  |
| --- | --- | --- | --- |
| `status` | `number` | always there |  |
| `ok` | `boolean` | always there | Whether the status is a 2xx. |
| `headers` | `{ get(name: string): string \| null, has(name: string): boolean, getSetCookie(): string[] }` | always there | A name can be in any case. get joins what comes more than once, and getSetCookie has the cookies one by one. |
| `text` | `() => string` | always there |  |
| `json` | `() => any` | always there | Throws a problem of the kind uncertain if it isn't JSON. |
| `bytes` | `() => Uint8Array` | always there |  |
| `expect` | `(say?: Record<string, string>) => Response` | always there | Throws a problem of the kind status for anything but a 2xx, with the text for that status: { 401: "…", other: "…" }. |

### Problem

| Key | Type |  |  |
| --- | --- | --- | --- |
| `message` | `string` | always there | The text. |
| `kind` | `"invalid" \| "refused" \| "expired" \| "uncertain" \| "status" \| "no_thread" \| "other" \| "private" \| "timeout" \| "unreachable" \| "too_large"` | always there | Out of fetch come private (the address is in a network that this plugin can't reach), timeout, unreachable and too_large, and invalid with the field if a setting can't be sent. |
| `field` | `string` |  | For invalid: the setting that's wrong. |
| `code` | `number` |  | For status: the status of the answer. |
| `after` | `number` |  | For status: how long the service wants to be left alone, if it said that. In seconds. |

### TextEncoder

| Key | Type |  |  |
| --- | --- | --- | --- |
| `encoding` | `string` | always there | utf-8 |
| `encode` | `(text?: string) => Uint8Array` | always there |  |

### TextDecoder

| Key | Type |  |  |
| --- | --- | --- | --- |
| `constructor` | `(name?: string, options?: { fatal?: boolean })` | always there | With fatal it throws for bytes that aren't UTF-8. Otherwise they become a question mark in a diamond. |
| `encoding` | `string` | always there | utf-8 |
| `fatal` | `boolean` | always there |  |
| `decode` | `(data?: Uint8Array \| ArrayBuffer) => string` | always there |  |

### Uint8Array

As in the language, and these besides.

| Key | Type |  |  |
| --- | --- | --- | --- |
| `toHex` | `() => string` | always there | This and the next one are as in the standard. |
| `toBase64` | `(options?: { alphabet?: "base64" \| "base64url", omitPadding?: boolean }) => string` | always there |  |

## The other types

| Name | Type |  |
| --- | --- | --- |
| `Hash` | `"sha256" \| "sha512" \| "sha1"` |  |
| `Cipher` | `"aes-gcm" \| "aes-cbc"` |  |
| `Signature` | `"RS256" \| "ES256"` |  |
| `Bytes` | `string \| Uint8Array` | A text stands for its bytes in UTF-8. Anything else is a mistake, undefined too. |

## Limits

If an answer or all the answers together are too large, `fetch` throws a problem of kind `too_large`, which `catch` can handle. Firstline cuts off `console.log` at its limit. Going over the number of requests or running out of time for the call ends the call before `catch` can run.

| What | How much |
| --- | --- |
| Requests | 100, with 10 seconds each |
| A request | 2 MB of body, 100 headers, 64 KB of address and headers |
| An answer | 2 MB, of which 64 KB headers |
| All answers together | 16 MB |
| Calculating | 2 seconds of a processor between two requests |
| What it returns | 2 MB of JSON, and 5000 entries in a list |
| `state` | 64 KB of JSON |
| `console.log` | 64 KB. The rest is left out |
| The code itself | 1 MB |
