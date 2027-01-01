# Adding an integration

Every provider is a package of its own. To add one:

1. Make a directory below its family, such as `internal/paging/channels/bell`, with a `Definition()` in it.
2. Add its line to [internal/providers/providers.go](../internal/providers/providers.go).
3. Run `mise run api`, which generates the kinds in the domain, the console's catalog, the OpenAPI document and the client's types.
4. Run `go test ./...`. The contract tests take every registered provider, so yours is in them already. Set `FIRSTLINE_TEST_POSTGRES_DSN` to use both databases.

| Family | Interface package | Contract tests | Example |
| --- | --- | --- | --- |
| [Alert sources](#alert-sources) | `internal/ingest/sources` | `sourcestest` | [doorbell](../internal/providers/examples/doorbell/doorbell.go) |
| [Channels](#channels) | `internal/paging/channels` | `channelstest` | [bell](../internal/providers/examples/bell/bell.go) |
| [Publish targets](#publish-targets) | `internal/publish/targets` | `targetstest` | [preview](../internal/providers/examples/preview/preview.go) |
| [Code hosts](#code-hosts) | `internal/codehost` | `codehosttest` | [localrunner](../internal/providers/examples/localrunner/localrunner.go) |
| [Engines](#engines) | `internal/responder/engines` | `enginestest` | [quiet](../internal/providers/examples/quiet/quiet.go) |
| [Secret stores](#secret-stores) | `internal/requests/secretstores` | `secretstorestest` | [locker](../internal/providers/examples/locker/locker.go) |
| [Importers](#importers) | `internal/monitor/importers` | `importerstest` | [bookmarks](../internal/providers/examples/bookmarks/bookmarks.go) |

The examples are complete. Only their own test registers them, so they never turn up in the console. Start with a copy of one.

A provider imports its family's interface package, `internal/integration` and libraries, and nothing else of Firstline. A test holds everyone to that. The two engines are older than the rule and use more; the test has the list.

## Describing it

`integration.Info` has what every family needs:

- **`Kind`** is lowercase and permanent, because rows and config files keep it.
- **`Fields`** become the form. `Info.Check` checks them, with patterns last. `Secret` marks what has to stay out of logs and errors; `Required` and `Optional` set it for the type `secret`.
- **`Capabilities`** switch on what a provider can do beyond the minimum. Each family's `Definition` lists its own. Firstline passes in a credential, a mailer or a callback address only with the capability for it.
- **`Order`** moves a provider down the list people choose from. Those with the same number keep the order of registration, which is also the order in the API's description.
- **`Display`** is what the console shows about it: an icon, the steps to set up the other tool, the form for a credential, what a key looks like, how to install and sign in. It's plain text and Markdown. The console needs no code for a new provider.

A mistake in any of it stops the tests and the start, with the reason.

`integration.Runtime` has an HTTP client that follows the operator's rules about addresses, a clock and a log that takes fixed events only. The client is shared, so a provider can't reach its settings. Pass the context to every request.

Errors end up in the log, the database and the console, so they mustn't repeat an address, a credential or what a server answered. Firstline looks through them once more and replaces one that has a credential in it.

## Alert sources

`Parse` turns a message into signals. It gets no way to call anybody. The receiver has checked the token, the size and the encoding by then, and removes duplicates afterwards. It runs before Firstline locks anything, and once more if somebody changed the source's settings meanwhile. So it must not have effects of its own.

- Choose an `ExternalKey` that stays the same for the same thing. Everyone who can sign in sees it. If the tool's ID opens something, return the signal through `sources.ByHash`, which leaves only its hash.
- Return a `Heartbeat` for a test message, since nothing would ever resolve it.
- Name the headers it needs in `Headers`. It sees no others.
- `Example` is a real message. Put more of them into `testdata`.
- The settings are ordinary JSON that everyone who can see the source can read, so keep secrets out of them. The console only has a form for the fields of the `mapping` capability.

## Channels

`Build` makes a channel from checked settings, and `Send` sends one page. `channels.Request` and `channels.Post` keep addresses and answers out of errors, and notice a rate limit. A library that does its own requests needs `ResponseError` and `Unreachable` for that. Shorten the text to the provider's limit with `Message.Fit`, which leaves the links whole, and set `Longest` so that the contract tries a page that's too long.

Send as loud as the provider can, because the page may have to wake somebody. Only `Message.CanWait` allows a quieter level, for a page that isn't urgent and reaches somebody within the hours they chose. If the phone needs settings of its own for that, say which in `Display.Guide`. The console shows them beside the channel, with the test. `Message.Final` means that nobody has to respond: a test, which is as loud as an urgent page, or a word to somebody about their own phone.

Return `ErrRefused` when trying again can't help, `ErrInvalidReply` when nobody can tell whether the page arrived, and `Expired` when the address is gone for good, which switches the channel off.

The settings are stored encrypted as a whole. Leaving them out of an edit keeps them, and an object replaces them all.

- `receipt` asks about one page until somebody acknowledges it, `updates` reads an inbox that several pages share, and `callback` takes a signed form from the provider.
- `repeat` is for a provider that repeats a page by itself. Set how long, and `Cancel`. Firstline keeps what's needed to cancel until it worked, even when the channel is deleted. That doesn't take a `receipt`.
- `title` is for a channel that only passes on the title, like a phone call. What can wait for the next message then waits for one that shows it. If an approval waits, `Message.Asks` says which, for such a channel to pass on too.
- `subscription` is for Web Push. Such a message carries `ArrivedURL`, where the device says that it showed it, and `Reports` says whether this one has done so before.
- `Watch` lets the watchdog use the channel too. Set `Watch.Acts` only if the provider says who pressed a button. Then `Send` shows `Actions`, and `Poll` reports a press in `Pressed`, but only by somebody who may.

### Incident chats

Add the `chat` capability to a channel and implement [channels.Chat](../internal/paging/channels/chat.go). Everything about incidents, accounts and approvals is done outside the adapter, which never has to know what a post is for. There are two examples. [Letter](../internal/providers/examples/letter/letter.go) reads a queue and only has plain messages. [Intercom](../internal/providers/examples/intercom/intercom.go) holds a connection and uses threads, buttons and forms.

`Send` still delivers pages. Put `Message.Button` on a button and leave `AckURL` out, because that link works for everybody who can read it. `Write` returns the ID of the message, or of the thread for a new topic, as a string in whatever form the app uses. Send a post with the context from `channels.SeeThrough`, so a shutdown doesn't cut it off after the app took it. Preserve reply targets, silence and the distinction between text, code and buttons. Declare editing, buttons, threads, forms, drafts, files, reactions and pins through `Features`, and set `Under` if a thread hangs from a card. If people can't write a command with a slash in front, set `Command` to what they write instead, such as `/firstline `. The help then says it that way. `Features` can depend on the address, when a private chat has no threads or, with `Rings`, can't be quiet. An app without editing gets a new card when the incident itself changes, but not for each step of the responder.

`Connect` opens a connection and returns once the app has let the bot in. Firstline has one per bot at a time, reads it and closes it.

- **With a queue** (`Features().Queue`), `Read` starts after the number it's given, and each update has a higher one. That's all.
- **Without one**, give each thing that comes in the app's own ID as `Event`. The same thing has to have the same ID when it comes again, also if you looked it up. When the app wants to hear that something arrived, set `AnswerBy` a little before its limit and confirm it in `Received`. Return `channels.ErrClosed` when the connection has ended or the app wants another one. Nothing in `Read` may wait for the app, because a press can't: ask for what's missing beside it. A press that the app has called failed must not count later. `Missed` looks up what people wrote in one place since a time, after nobody listened for a while. If that fails, return the error, and Firstline asks again.

`channels.Dial` opens a WebSocket that follows the operator's rules about addresses, notices a dead line and keeps the address out of errors.

The sender's account must come from the app, never from the text. `Address` returns the destination and, only for a private chat, its account. Both are the same then. If the app has other IDs for its private chats, find the right one in the adapter. Set `Forwarded` on a message that somebody else wrote, and `ToBot` on one that mentions the bot or replies to it, because in a group only what's meant for the bot is read. Text from outside must not mention people, hide where a link leads or end a block of code. Only offer approval where the adapter can identify the sender and show the action exactly.

Keep configuration, raw responses and message contents out of errors. Return `channels.ErrNoThread` when a thread was deleted, `StatusError(400)` for one post that the app refuses and for a message that's gone, and a 429 with its wait. A `channels.ChatProblem` says in your own words what somebody has to change, and shows on the channel's page.

Return the owner's switches from `Preferences`. With `EveryIncident` the chat also shows the incidents that nobody is paged for. A block with `At` shows a time in the reader's zone after its summary. What a tool is called in pages, chats and approvals comes from `toolActions` in [words.ts](../web/src/lib/words.ts), and `mise run api` copies it. Give a new built-in tool its words there. A script or a connected server's tool keeps its own name. Chat switch edits may contain only the boolean fields. Other configuration edits still replace the whole object.

`Display.Chat` names the field for the address and the switch for approvals, and the console does the rest. `Linker` gives people the way to the bot. If its link can't carry the code, return the code as `Text`, and people send it to the bot themselves. With `Finder` and `Display.Chat.Rooms` people pick a chat instead of looking for its ID. `Configurer` sets up the bot itself.

When a kind can also be connected in a simpler way, such as an address that only takes pages, list both in `Display.Ways`, with the fields and the steps of each. The settings then say which way they're for. Those that are stored already keep working if their way still has the same fields. Put an example of every other way in `Others`.

`channelstest.ChatProblems` holds every chat to this. It needs a fake of the app that answers the way its documentation says. A test makes sure that each chat runs it. `chattest.Night` plays an incident with the same fake and Firstline's real services, from the page to the end, with presses that come twice, a dropped connection and another replica in between.

Say the same thing in the same words as the other chats. [say.go](../internal/paging/channels/say.go) has the commands and what they do, the sentences for something that's too long, times, cutting and escaping links, and what's left of a page when an app refuses its buttons or its layout.

Every chat takes its settings as strings. The switches are `topics` (default `"true"`), `everyIncident` (default `"false"`) and `approve` (default `"false"`). `approve` has no effect while the channel's owner [approves with a passkey](passkeys.md#ask-for-it-before-you-approve).

| Kind | Settings of a bot | Only pages |
| --- | --- | --- |
| `telegram` | `botToken`, and `chatId` as a number | |
| `slack` | `appToken`, `botToken`, and `channel` with the ID of a channel or an account | `url` |
| `discord` | `botToken`, and `channel` with the ID of a channel, or of an account with an `@` in front | `url` |

See [Telegram](telegram.md), [Slack](slack.md) and [Discord](discord.md) for setup and use, and for the documentation that each adapter follows. Telegram's uses [Bot API messages and updates](https://core.telegram.org/bots/api), [private Start links](https://core.telegram.org/bots/features#deep-linking) and [Telegram’s sending limits](https://core.telegram.org/bots/faq#my-bot-is-hitting-limits-how-do-i-avoid-this).

## Publish targets

`Upload` makes the place hold a set of files. `Files.Diff` compares them with the manifest of the last time and says what to write first: pages come after what they need. Leave files alone that aren't Firstline's. Without the `credential` capability there's no secret, and with it `Display.Credential` is the form for a new one and the field `secretName` has its name.

The settings are the fields of `domain.PublishTarget`, which the API and the config files share. A provider picks from them. A new one needs a change there.

## Code hosts

`Address` recognises a repository and turns its address into the one for people. A kind that takes any server sets `Fallback`, and one that knows its own address goes before it.

`Open` gets a token only with `token`, and one from the connected GitHub App only with `app`. A host without either needs no credential. `Prepare` makes the request before the change is claimed. `Start` is called once. If its answer is lost, `Find` looks for the run by the ID of the change, and `Follow` waits for the result.

Firstline does the approval, reads the files, keeps the token and checks the result.

## Engines

`Status` says whether it can work, and `Turn` takes it through one turn. The caller puts messages into the inbox while it runs, and the engine says which ones it took. An engine that speaks MCP gets an address and a token for the tools. Return `engines.Failed` with the kind that fits, because that decides whether Firstline tries again or hands over.

Set `Display.SignIn` when it needs a key. Engines that name the same secret share it. With `install`, implement `Installer`; the API then has a route to install it.

With `search`, implement `Searcher`, which looks something up on the web. Return only addresses that the search itself gave you, never one that just a model wrote. Search once, keep to `limitUSD`, and say what it cost, also when it fails.

## Secret stores

`Build` makes a store from checked settings and calls nobody. `Check` signs in, `List` says what there is to choose from without any value, and `Fetch` returns one value. Firstline opens a store for one test or for all the secrets of one request, and drops it afterwards. Sign in once and keep the token in it. Each secret and each test gets 10 seconds, however many calls that takes. Firstline seals the login, keeps no value it read, and does the audit log and the masking.

- `secretstores.Ask` sends a request and reads the JSON it gets back. It stops at 8 MB or 260,000 values, because many tiny ones take far more memory than the answer itself, and says in fixed words what went wrong, by what the server answered: a certificate from an unknown authority, a page to sign in, plain HTTP at a port for HTTPS. Your part is what a refusal means, for which it hands you the answer. Return `secretstores.ErrOther` for one that your store wouldn't give.
- `Display.Key` is the field for a key. What a key looks like is up to the store: a name, an ID, or a path with a field and a version. Its `Pattern` refuses what can't be one, before anything is asked.
- If a store takes several spellings of one key, set `Plain`, which gives the one that they share, and use it in `Fetch` too. The responder can't ask again for a key that somebody rejected, and this is how Firstline knows that it's the same one.
- `List` may return folders or items instead of single secrets. `StoreKey.Key` is then how a key begins, and has to be something that `Pattern` refuses. Set `StoreKey.Name` when the key alone says nothing to people. The responder's search for keys goes through `List` too, if an admin allowed it for the store, so its errors have to be in fixed words.
- Return `""` when the store answers but doesn't show the value. A placeholder must never pass for one, because Firstline would send it.
- The fields of the type `secret`, marked as `Secret`, are the login. It stays when other settings change, unless one of the type `url` does, because that could send it to somebody else. So give every setting that decides where the login goes that type. If it's only a part of an address, such as a region, name it in `Leads` instead. A store without a login has no such field.
- Return `integration.Invalid` from `Build` for what the fields can't say, such as two ways to sign in at once.
- `secretstorestest.Problems` holds every store to this, with a service that never says yes. `secretstorestest.ServiceProblems` goes on from there, with a copy of the service that has what it's asked for, and lets each later request go wrong in turn. Your package runs it with a fake that answers the way the service's documentation says. A test makes sure that each store does.
- A store that holds on to something, such as a process or a connection, needs a `Close() error`. Firstline calls it once for each store that `Build` returned, as soon as it has the secrets.

## Importers

`Read` returns everything that another tool watches, as monitors of Firstline. It gets either settings, such as an address and a key, or with the capability `file` the path of an uploaded file. Both are used once and not kept, and it has 30 seconds. It changes nothing in the other tool. Firstline then finds names and slugs that are free, checks the settings, and takes the component, impact and grace from the check that the tool's source has. People see all of that before anything is added. [Monitoring](monitoring.md#moving-from-another-tool) describes it from their side.

- Use the source's `Kind` if there is one, and as the `Key` what the source uses for its `ExternalKey`. That's how the old check is found, and what the new monitor is compared with. Firstline hashes a UUID here as well.
- `Address` is for a job that can go on reporting to the UUID it has.
- Say in `Changed` what will be different, and in `Refused` why something can't come in. Return those too, so that nobody misses one.
- Name a login, a key or a header that stays behind, and never show it.
- A file or an answer can come from anywhere, and a small one can stand for gigabytes. Read only what's needed, stop at `importers.MostEntries` and `importers.MostText` while reading, and leave nothing beside a file.
- A file can be up to 4 GB. If there's a command that makes a small copy, put it first in the guide as `Code`. Firstline repeats it when a file is too large.
- Return `integration.Invalid` with the setting or `file`, and say in fixed words what's wrong with it.

## Providers of a plugin

A [plugin](plugins.md) is for what people know about their apps: requests, runbooks, check rules and tool servers. One with code can add a [secret store](plugins-code.md). `internal/plugin/fit` makes it out of the file, and its comment says how to add another family. `Registry.Replace` takes all providers that a plugin has in one family, while Firstline runs, and with none it takes the plugin out. It returns an error where `Register` would stop the program, and `Registry.Check` says the same beforehand. A family with rules of its own has both functions itself, as `secretstores` does, so that they count for a plugin too.

- The kind starts with the plugin's ID and a dot, such as `acme.bell`. No kind that's built in has a dot.
- The plugin needs a name, an author and a version, none of them with characters that nobody can see. A plugin without providers may leave the author out.
- They come after those that are built in, in every list, and can't have the name of one.
- Ask the registry each time instead of keeping a list of kinds. `domain` can't import it, so it's given the function to ask.
- The console has those that are built in in its own files, and gets the others from `GET /api/v1/integrations`. It says who wrote them wherever people choose or trust one, and shows invisible characters, because everything a plugin says about itself is text from outside.

## When a provider is gone

After a downgrade, or when somebody removes a provider or its plugin, the database and config files still name it. An older version only starts if the database hasn't changed since, which the release notes say. Firstline works without the provider:

- Its page in the console says that this version doesn't have it, and admins see the whole list on the overview. It can be deleted there.
- A source answers its messages with the reason, and its checks stay as they were.
- Pages go out through the other channels. The page's own list says why this one failed.
- The other publish targets go on. Saving them keeps the settings of the one that's gone.
- The responder hands over to people until somebody chooses another engine.
- A named request with a secret from a store that's gone fails before anything is sent, and says why. The others go on, and saving them keeps the store as it is.
- A change that waits for a code host is withdrawn, and one that has started ends as unknown.
- The server applies the rest of its config files, leaves alone what a file says about the provider, and names the file and line. If a secret store isn't here yet, or still has another kind, that goes for its secrets too, and for the requests that use them. `firstline apply` refuses instead, so that a typo doesn't go unnoticed.
- The watchdog skips the channel and logs that. It refuses to start when it has no other.

Nobody can choose it again meanwhile. The API's description names the kinds that are built in, as examples, because plugins add others. So whoever sends one that isn't there gets a 422 that names it, and those that there are.

## What stays outside

These know a provider by name, each for a reason:

| Where | Why |
| --- | --- |
| "This device" and "Pair a phone" in the console, `/channels/webpush-key`, `/channels/pairing`, `/device/`, the server's push keys | Only the browser or phone that gets the pages can ask for permission and give out its address, and it needs the server's key first. [Both apps](apps.md) use Web Push. The iPhone app gets its address from [the relay](apps.md#the-relay). |
| The GitHub connection: its pages, its API, the `githubApp` settings and "The GitHub App" in the repository form | It's one app for reading repositories and starting workflows, with its own key and sign-in at GitHub. The settings are stored and in the API. `internal/githubapp` and `internal/repository` also use how the `github` package reads GitHub's answers. |
| `ANTHROPIC_API_KEY`, `FIRSTLINE_CLAUDE_BIN`, `FIRSTLINE_CLAUDE_VERSION`, `firstline claude` | People's deployments use these names, and signing in needs a terminal on the server. |
| `sonnet` as the usual model | It's the default of a setting that all engines share. |
| `url`, `token`, `user`, `chatId` and `to` in the watchdog's file | The file can't change its shape. A channel says which of them it uses. |
| Known shapes of credentials in `internal/redact` | It masks them in any text, wherever they come from. |
| The routes `/responder/KIND/install` | The kinds are in the API's description, so that clients can check them. They're generated. |
| Sentences with examples, such as "a website in Kuma" | They explain an idea. Nothing depends on them. |

## A future process boundary

A provider could later run in a process of its own. Everything it gets is a message already: its settings, one input, a deadline and limited access to the network. The interfaces have no database handle and no key of Firstline's, apart from those of the two engines.

Before there's a transport, decide how to sign and isolate plugins, agree on versions, grant access, limit resources, handle crashes and prevent a page from being sent twice.
