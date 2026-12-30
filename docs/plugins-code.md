# Writing a plugin with code

Requests and runbooks need no code. [Writing one](plugins.md#writing-one) is about those. Code is for teaching Firstline to talk with something new. Today that's a **secret store**: a place where people keep passwords and keys, which Firstline then reads like the ones that are built in.

You write JavaScript in one file, and Firstline brings everything that runs it. There's no Node.js, nothing to compile and nothing to install.

## Start

You need the `firstline` binary and an editor. On a Mac or on Windows, use the image:

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/plugin" -w /plugin \
  ghcr.io/zackpollard/firstline plugin new secret-store my-vault
```

That makes a folder whose tests pass already:

```
my-vault/
  plugin.yaml       what it's called, where it may send requests, what people enter
  main.js           the code
  tests/            one call each, with the answers that it gets
  firstline.d.ts    what the code can use. An editor goes by it
  jsconfig.json
  README.md
```

## Change it

**1. Say where it goes.** In `plugin.yaml`, `network` lists every address that the code can reach. `setting: address` is what somebody enters in the field `address`. `host: api.example.com` is for a service that's always in the same place. Nothing else can be reached.

**2. Let Firstline handle the login.** `headers: { Authorization: "Bearer {token}" }` adds what somebody entered to each request to that address. The code never sees it, so it can't leak it either. If the service wants something else, such as a signature, give the field `read: true`. People are then told that the code gets it.

**3. Write three functions.** `main.js` exports them under the `kind` that `plugin.yaml` names:

```js
exports.secrets = {
  check({ settings }) {}, // for "Test login". It throws if something's wrong
  list({ settings }) {}, // the keys that there are, as [{ key, name }], and never a value
  fetch({ settings }, key) {}, // the value of one, as text
};
```

`fetch(address)` sends a request and waits for the answer, so there's nothing to await. `.expect({ 401: "it refused. Check the token" })` throws those words for a 401, and other words of its own for anything else that isn't a 2xx. `.json()` reads the answer. [Every name and every limit](plugins-reference.md) is on a page of its own.

**4. Describe a key.** `key.pattern` says what a key looks like. It has to fit the whole key, and should allow only one way to write each. If `12` and `012` were the same secret, somebody could refuse one and be asked for the other.

## Say what went wrong

What you throw with `problem("…")`, and what `expect` throws, is for people: they read it where they set up the store. Start small and say what helps, as in "it refused. Check the token".

One case is different. If `fetch` got a good answer (200 to 299) and then throws a problem, Firstline doesn't pass your words on, because the secret could be in them and they'd end up in an incident. They're on the plugin's page. `test` and `try` show you all of them.

Anything else that's thrown counts as a mistake in the code. People only see that the plugin failed. The text and the line are on the plugin's page, together with what the code wrote with `console.log`.

## Keep a sign-in

If a service gives you a token that lasts, keep it in `state`. Here the login is a secret field called `key` with `read: true`.

```js
function token({ settings, state }) {
  if (!state.token) {
    state.token = fetch(settings.address + "/login", {
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body: form({ key: settings.key }),
    }).expect().json().token;
  }
  return state.token;
}
```

`state` can be old or empty at any call. If the call fails and the last request got a 401 or 403, Firstline forgets the saved state. It tries once more with empty state only if the call started with saved state, there's time left and no earlier request could have changed anything at the service. A refusal in the body of a 200 answer doesn't count.

## Test

`firstline plugin test my-vault` runs the code on the answers in `tests/`. Nothing is sent. Each file is one call:

```yaml
call: secrets.fetch
input: database-password
answers:
  - request: GET https://app.example.invalid/api/secrets/database-password
    status: 200
    json: { value: open-sesame }
returns: open-sesame
```

Write `problem:` in place of `returns:` for a call that has to fail. Besides yours, it runs tests that every store has to pass: it can't show a login in a message, and a service that fails mustn't look like one without secrets.

`firstline plugin try` asks the real service, once:

```sh
firstline plugin try --set address=https://vault.example.com secrets.fetch database-password
```

It asks you for the login, or reads it from one line of a file with `--file token=path`. It shows each request with the login masked, shows the body of a failed answer and says how long the value is. **`--show` reveals logins**, successful answers and the value itself. Either way, it cuts each body at 4,000 bytes.

## Share it

`firstline plugin show` prints what somebody reads before they install it. Read it as if you didn't know the plugin. `firstline plugin pack` runs the tests and writes `my-vault-0.1.0.json` with its SHA-256. The same folder always makes the same file.

For a change, raise `version` first. These stay the same for good: the `id`, each `kind`, and the names of the fields. Somebody's store goes by them. An update that leaves out something that's in use can't be installed there.

[Acme lockers](../plugins/examples/lockers) is a whole one, with every line explained.

A plugin that starts from the template or an example has Firstline's licence, [AGPL-3.0](../LICENSE).
