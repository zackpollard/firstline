# The console

One person, often on a phone at 3 a.m., uses this to see what broke, what the responder is doing about it, and whether it needs them. When a choice isn't obvious, pick what helps that person.

It's a single-page app: Svelte 5 with runes, SvelteKit 3 with the static adapter, TypeScript, Tailwind 4. The server serves the files at `/app` and the API at `/api/v1`.

```sh
npm ci
npm run demo     # the whole console with an API in memory, at http://localhost:5173/app
npm run dev      # the same against a real server on localhost:8080
npm run check    # types and Svelte warnings; both must be zero
npm test
npm run build    # writes build/
npm run format   # before every commit
npm run api      # rewrites src/lib/api/schema.d.ts after openapi.json changed
```

Start with the demo and open **[/app/kit](http://localhost:5173/app/kit)**. It shows every component in every state, and `src/demo/kit/Kit.svelte` is the code to copy from.

## Where things are

| Path                 | What                                                                                                                |
| -------------------- | ------------------------------------------------------------------------------------------------------------------- |
| `src/routes/(app)/`  | Pages for people who are signed in.                                                                                 |
| `src/routes/(auth)/` | Login and first-run setup.                                                                                          |
| `src/lib/ui/`        | The kit. Import from `#lib/ui/index.ts`.                                                                            |
| `src/lib/words.ts`   | The label, colour, shape and meaning of every status in the API.                                                    |
| `src/lib/data/`      | Loading data and keeping it live.                                                                                   |
| `src/lib/needs/`     | What needs this person: the orange strip, the sheet, and one component each for an approval, a question and a page. |
| `src/lib/parts/`     | Pieces that more than one section uses.                                                                             |
| `src/lib/room/`      | What an incident does, how it ends, what outsiders read about it: the logic with its tests.                         |
| `src/lib/config/`    | What the components, signals, maintenance and runbooks pages share, and the logic behind them.                      |
| `src/lib/shell/`     | Navigation and everything else around a page.                                                                       |
| `src/lib/plugins/`   | Looking at a plugin's file, picking from it, and what becomes of that.                                              |
| `src/lib/people/`    | Hours, rotas, policy rules, suggested ones and channels: the logic with its tests, and what several pages use.      |
| `src/demo/`          | The API in memory, and the kit page. Never in a build.                                                              |
| `browser/`           | Passkeys in a real Chrome, against the real server: `mise run browser`. CI runs it too.                             |

### Routes

Each page has its own folder. Work in yours, and put components that only it uses beside it.

| Address                                                                                                                              | Folder in `(app)/`                                |
| ------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------- |
| `/`                                                                                                                                  | `+page.svelte`                                    |
| `/incidents`, `/incidents/new`, `/incidents/{number}`                                                                                | `incidents/`, `incidents/new/`, `incidents/[id]/` |
| `/components`, `/components/dependencies`, `/components/{id}`                                                                        | `components/(list)/…`, `components/[id]/`         |
| `/signals`, then `checks`, `rules`, `monitors`, `changes`                                                                            | `signals/…`                                       |
| `/signals/monitors/{id}`, `/signals/monitors/import`, `/signals/monitors/comparing`                                                  | `signals/monitors/…`                              |
| `/maintenance`, `/maintenance/{id}`                                                                                                  | `maintenance/`, `maintenance/[id]/`               |
| `/on-call`, then `rotas`, `escalation`, `channels`                                                                                   | `on-call/…`                                       |
| `/responder`, then `policy`, `runners`, `tools`, `activity`                                                                          | `responder/…`                                     |
| `/memory`, `/memory/new`, `/memory/{id}`                                                                                             | `memory/`, `memory/new/`, `memory/[id]/`          |
| `/runbooks`, `/runbooks/new`, `/runbooks/{id}`                                                                                       | `runbooks/`, `runbooks/new/`, `runbooks/[id]/`    |
| `/settings`, then `detection`, `paging`, `people`, `tokens`, `secrets`, `subscribers`, `publishing`, `plugins`, `retention`, `audit` | `settings/…`                                      |
| `/settings/plugins/add`, `/settings/plugins/{id}`                                                                                    | `settings/plugins/…`                              |
| `/me`                                                                                                                                | `me/`                                             |

Signals, On call, Responder and Settings have their heading and tabs in `+layout.svelte`. Their pages start with `<PageTitle title="Checks · Signals" />` and then sections. Every other page starts with `<PageHeader>`, and so does a page below a section that has its own heading: its file is called `+page@(app).svelte`, which leaves the section's heading and tabs out.

Something that two sections need goes in `src/lib/parts/`, one component per file: `PrivateWarning` for text that outsiders will read, with the words that nobody may publish, `NeedsRole` in place of a page that someone's role doesn't let them use, `CallStatus` for how a tool call ended and whether it may have run, `PasskeyPlace` for why passkeys don't work at this address or in this browser, `NoPasskey` for what to do when one can't be found. The rest about passkeys is in `src/lib/passkeys.ts`.

## A page

```svelte
<script lang="ts">
  import { resolve } from '$app/paths';
  import { api, call, type Runbook } from '#lib/api/index.ts';
  import { resource } from '#lib/data/index.ts';
  import { Button, Empty, Loadable, PageHeader, Section, Table, Time } from '#lib/ui/index.ts';

  const runbooks = resource((signal) => call(api.GET('/api/v1/runbooks', { signal })), { on: ['settings.changed'] });
</script>

{#snippet title(r: Runbook)}<a href={resolve(`runbooks/${r.id}`)}>{r.title}</a>{/snippet}
{#snippet changed(r: Runbook)}<Time at={r.updatedAt} />{/snippet}

<PageHeader title="Runbooks" lede="What the responder should know before it touches something." />
<Loadable from={runbooks}>
  {#snippet children(list)}
    {#if list.length}
      <Table
        rows={list}
        key={(r) => r.id}
        label="Runbooks"
        columns={[
          { label: 'Title', cell: title, sort: (r) => r.title },
          { label: 'Changed', cell: changed }
        ]}
      />
    {:else}
      <Empty title="No runbooks yet">Write down what you'd tell a colleague who has to fix this at night.</Empty>
    {/if}
  {/snippet}
</Loadable>
```

## Loading data

`resource(load, options)` loads when the component mounts and follows live updates until it's gone. It has `data`, `error`, `pending`, `loading`, `refresh()` and `set(data)`. `<Loadable from={it}>` shows the right thing for each state.

- What `load` reads before its first `await` is tracked: `page.params.id`, a filter. When it changes, the data is cleared and loaded again. Pass `keep: true` for filters and search, so the old rows stay up meanwhile.
- Components, groups, people, runners, settings and the overview are already loaded once for everyone: `shared.components.data`. Don't load them again.
- `shared.waiting` has the pages that nobody answered, with how the messages of the round that's going on went. Read those with `deliveriesOf(page)`. `reachNews` in `src/lib/needs/reach.ts` says in words when a page reached nobody. After a load that failed it isn't known any more: ask `reachUnknown(page)` and say so.
- The incident room has only the start of a long tool output and says so with `outputCut`. Load the whole call when someone opens it.
- For the name behind an ID: `names.component(id)`, `names.user(id)`, `names.runner(id)`. For an `actor`: `<Who {actor} />`.
- In a `load` function in `+page.ts`, pass its `fetch` on. You rarely need one; `resource` is the normal way.

## Live updates

The server publishes an event when something changes. `on` says which ones make the data out of date, and `when` narrows that down:

```ts
const room = resource((signal) => call(api.GET('/api/v1/incidents/{id}/room', { params: { path: { id } }, signal })), {
  on: ['message.added', 'toolcall.changed', 'question.changed', 'page.changed', 'run.changed'],
  when: (e) => e.incidentId === incidentId
});
```

Event types are in `src/lib/data/events.ts`; `incident.*` means the whole family. A burst of events causes one load. After a lost connection everything on screen loads again, so a missed event does no harm.

A monitor that's fine publishes nothing: that would be an event a minute for each of them. Pages that show when one was last looked at pass `maxAge` as well, and load again once what they have is that old. Nothing else should need it.

`patch(data, event)` applies an event without loading. Use it only where loading each time is too much, such as a long timeline, and return `undefined` when the event isn't enough. The API doesn't promise what `event.data` holds.

An incident's events carry its ID, while its address has the number. Load the incident first and compare with `incident.id`.

## Changing something

A button whose `onclick` returns a promise shows that it's working, ignores more presses, and turns an error into a toast:

```svelte
<Button
  needs="responder"
  onclick={async () => {
    await call(api.POST('/api/v1/maintenance/{id}/start', { params: { path: { id } } }));
    toast.ok('Maintenance started.');
    await planned.refresh();
  }}
>
  Start now
</Button>
```

Call `refresh()` or `set()` after a write. The event gets there too, but up to a second later. `set()` loads again soon after, because a slow answer can be older than what someone else has saved since.

Someone can close a dialog while it saves and open it for something else. What comes back late must only touch the form it was sent from: see the policy page.

A 409 means that something changed meanwhile, and its message says what: show it, and load the thing again. It's about this answer only. Whether an action ran is told by the call itself: `ran` is `yes`, `no` or `unknown`, and only Firstline sets it. Never read that from the output, which is the tool's. `src/lib/room/calls.ts` has the words.

Most writes replace a whole object, and what's left out is emptied or goes back to its default. So send everything that was there:

- Settings go through `saveSettings(section, changes)`, with only what someone changed. It reads the section again, puts the changes in and sends all of it. Changes can be a function of what's there now, for lists that several people add to: see `mergedList`. When a change needs a yes first, use `saveOnceAgreed`, which decides that by what the server has and not by what the page shows. The server has no version for a section, so two saves in the same moment can still overwrite each other.
- Components go through `componentBody(…)`, from a copy that was loaded just before, so nobody else's change is put back.
- The lists of rules have a version. Load them with `versioned(…)` and change them with `ruleList`, which fails with `ListChanged` when somebody else was faster and has loaded the new list by then. What someone is writing stays in the form.
- A repository has a version too. Its form loads it with `versionOf(response)`, saves with `ifMatch(version)`, and after a 409 offers to load it again around what was typed.

Approving only puts it down. Firstline checks the call once more before it starts, so don't say that it runs. When asking for a tool fails, `mayHaveRun(error)` in `src/lib/room/calls.ts` tells a refusal from a failure that came after it may have started.

A write can remove the button that was pressed. Call `focusIfLost` from an effect once it's gone, so a keyboard goes on from the heading above it.

Errors are always an `ApiError`. `message` is ready to show, `fields` holds field errors, and `status` is 0 when the server couldn't be reached. Signing out on a 401 is taken care of.

## Forms

```svelte
<script lang="ts">
  const start = {
    name: '',
    slug: '',
    timezone: localTimezone,
    shiftDays: 7,
    startsAt: new Date().toISOString(),
    members: [] as string[]
  };
  const rota = form(start, async (values) => {
    await call(api.POST('/api/v1/rotas', { body: values }));
    toast.ok('Rota added.');
  });
</script>

<Dialog bind:open title="Add a rota">
  <Form of={rota} submit="Add rota" ondone={() => (open = false)} oncancel={() => (open = false)}>
    <Field name="name" label="Name"><Input bind:value={rota.values.name} /></Field>
    <Field name="members" label="People" help="In the order they take turns.">
      <Picker multiple bind:value={rota.values.members} options={people} />
    </Field>
  </Form>
</Dialog>
```

- `name` on a `Field` is the path in the request body, such as `steps[0].waitMinutes`. The server's error for it then shows up there. Errors without a field are listed above the button.
- The server does the checking. Throw `invalid('endsAt', 'Has to be after the start.')` only for what it can't know.
- Give `form` a copy of the object to edit. When another object is loaded, wrap the form in `{#key object.id}`. A form that stays on screen, such as settings, catches up with what others save: `$effect(() => page.follow(settings))`.
- The second argument of `send` has only what was changed, for requests that take a part. The third has the values it started from.
- `guard` on the form asks before leaving with unsaved changes. Use it for whole pages, such as a runbook.
- Config as code: when an object is `managed`, show `<Managed look="notice" />` and pass `blocked="…"` to the form. For a section of the settings that's `<SettingsLocked section="…" />` and `cantSave(section)`, which also cover people who aren't admins.
- Controls: `Input`, `Textarea`, `Select`, `Choice` (options that need explaining), `Picker` (long lists, one or several), `TagInput`, `PairsInput`, `Checkbox`, `Switch`, `DurationInput` (seconds), `TimezoneSelect`, `PasswordInput`, `SearchInput`. `options('severity')` from `words.ts` gives the options for an enum. For dates use `<Input type="datetime-local">` with `toLocalInput` and `fromLocalInput`.

## Dialogs

- `confirm({ title, body, action, danger, run })` for anything that can't be undone or that people outside notice. The title is a question that names the thing, the button repeats the verb, and the body says what else will happen. It's always on top, also of an open sheet.
- `Dialog` for one short task, `Sheet` for details beside the page. On phones both come up from the bottom.
- `SecretOnce` for tokens and addresses that the server shows only once. Keep its dialog open until the person closes it.

## Looks

- **Orange means "this needs you."** `call` and `look="call"` are for approvals, answers and acknowledgements, nothing else. The main button of a page is `primary`, which is ink.
- Statuses go through `<Status group="severity" value={…} />`. Never write a status word or pick its colour yourself, and never show colour without a shape or word.
- Pages are divided by `Section`s with a heavy rule, and by lines. No cards, and nothing boxed inside something boxed.
- Only the tokens in `src/app.css` exist. Tailwind's own colours, radii and shadows are off, so `text-white` does nothing.
- `sign` is the condensed lettering for headings and big figures. `figures` keeps digits in place where a number counts up.
- Times are `<Time at={…} />`, and `as="lasting"` after a state: "Offline for 2 days". Running durations are `<Elapsed since={…} />`, lengths `duration(ms)`. Short facts on one line go through `dotted([…])`.
- Links in text and tables have the class `link`, because touch screens have no hover to say what can be pressed. Only a row that is one big link goes without.
- Sections are `space-y-10` apart, columns `gap-x-12`.
- A list that can be added to has its button beside the heading. While it's empty, the button is in the `<Empty>` instead, as `primary`.
- Check each page at 390 px and 1440 px, in both themes. A grid needs `grid-cols-1` for phones, otherwise long lines push it wide.

## Words

Plain and specific, in sentence case, with no "please" and no exclamation marks. Say what happened and what to do next. Buttons don't end in "…": whatever can't be undone asks first, always. An `aria-label` starts with the text it replaces, so people can say what they see. The agent is "the responder". Times and names before adjectives.

## Who may do what

Roles are viewer, responder, admin. `needs="responder"` on a `Button`, menu item or `Switch` takes care of it. Within an incident, show actions disabled with the reason, so people know they exist. Leave out admin-only controls for everyone else: `{#if session.can('admin')}`. The server checks again either way.

## Text that isn't ours

Alerts, logs, tool output and what the responder writes may come from an attacker.

- Show Markdown only with `<Markdown>`, which drops everything but plain formatting. `{@html}` is used there and nowhere else.
- Show output with `<LogBlock>`, commands with `<CodeBlock>`.
- Wrap text that someone decides on in `visible(…)`, and tool arguments in `exactValue(…)`, so hidden characters can't disguise them.
- For a pending approval use `<Approval {call} />`. It shows `approvalAction`, which is Firstline's own rendering of the stored call, and keeps `approvalClaim` apart. Don't put an approval into words yourself.
- A rule that the responder suggests is `<SuggestedRules list={…} />`. `words`, `asked`, `place` and `warnings` are the server's, made from the rule and its records. `claims` is the responder's, and always stands behind "The responder says". Nothing waits for a suggestion, so it's never orange, never among what needs somebody and never in a count.
- `src/lib/people/blanks.ts` reads the pattern of a rule back as the text it was made from, `zpool status {name}`. It's the twin of `internal/policy/blanks.go`, and both are held to `internal/policy/testdata/blanks.json`. Only the server makes patterns.

## What an incident does to a component

An incident's component has four impacts. `impact` is the one that counts now, the worse of `checkImpact` (what its checks say) and `manualImpact` (a floor that someone set by hand, or null). Resolving clears all three, so what's over is told by `worstImpact`. `src/lib/room/affected.ts` has the words. A floor keeps an incident from resolving by itself, so wherever one can be set, say so.

## The demo

`src/demo/` is the API in memory: a critical incident with the responder halfway through, an approval, a question, two suggested rules, 20 components, and everything else a page could show. It takes every write, checks bodies against `openapi.json`, enforces roles, and moves the story on when you approve or answer.

The **Demo** button switches between admin, responder and viewer, drops the connection, ends the session, makes every page fail, breaks the config files, starts with an empty install, and starts over. Passwords are `firstline-demo`, and so is the setup token. `FIRSTLINE_DEMO_STILL=1 npm run demo` stops events from happening by themselves, for screenshots. `npm run build && npx vite preview --mode demo` runs the real bundle against it.

When the API gets a new operation, `npm run check` fails until `operations.ts` handles it. Tests can use it too: see `src/lib/needs/needs.test.ts`.

## Notifications and offline

The service worker shows pages that arrive by Web Push, and opens the console when the server can't be reached. It never stores API answers. `src/lib/push.ts` subscribes a browser; what it returns is the `config` of a `webpush` channel. The message from the server is JSON, `Message` in `internal/paging/channels`: `{ title, body, url, ackUrl?, urgent, final }`. A test is `final` and has an empty `url`.

## Don't

- add a UI library, an icon set or a date library. Icons are `@lucide/svelte/icons/<name>`;
- use `fetch`, `EventSource` or `localStorage` in a page;
- link with a bare string. `resolve('incidents')` adds the base path and checks that the page exists;
- poll. If an event is missing, ask for it. `maxAge` is for monitors only, see above;
- edit `schema.d.ts`, or work around a wrong type with `as`. Fix `openapi.json` at its source;
- change the kit for one page. Add to it when two pages need the same thing, and add that to the kit page.
