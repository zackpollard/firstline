# Firstline plugins in Rust

For plugins that add a secret store, a channel, an alert source or tools, compiled to WebAssembly. Most plugins are better off in JavaScript: it's shorter, anybody can read it before they install it, and there's nothing to compile. Rust is for large input, for code that you have already, and for whoever likes it better.

**No Firstline installs a module yet.** That comes with a later release, and the kit can still change until then. [Code in JavaScript](https://github.com/zackpollard/firstline/blob/main/docs/plugins-code.md) works today.

A module can calculate and ask Firstline for requests to the addresses in its file. It has no files, sockets or programs.

This kit is under [AGPL-3.0](LICENSE), and so is a plugin built with it.

## A secret store

`Cargo.toml`:

```toml
[package]
name = "lockers"
version = "1.0.0"
edition = "2024"
license = "AGPL-3.0-only"

[lib]
crate-type = ["cdylib"]

[dependencies]
firstline-plugin = { git = "https://github.com/zackpollard/firstline" }
serde = { version = "1", features = ["derive"] }

[profile.release]
opt-level = "s"
lto = true
strip = true
```

`src/lib.rs`:

```rust
//! Secrets from Acme's lockers, which have a number and a label.

use firstline_plugin::{Call, Result, SecretStore, StoreKey, get};
use serde::{Deserialize, de::DeserializeOwned};

struct Lockers;

fn ask<T: DeserializeOwned>(call: &Call, path: &str) -> Result<T> {
    get(call.text("address").to_string() + path)
        .send()?
        .expect(&[
            (401, "it refused. Check the token"),
            (404, "it has no locker with this number"),
        ])?
        .json()
}

#[derive(Deserialize)]
struct Me {}

#[derive(Deserialize)]
struct Locker {
    number: String,
    label: Option<String>,
}

#[derive(Deserialize)]
struct Content {
    secret: String,
}

impl SecretStore for Lockers {
    fn check(&self, call: &Call) -> Result<()> {
        ask::<Me>(call, "/me").map(|_| ())
    }

    fn list(&self, call: &Call) -> Result<Vec<StoreKey>> {
        let all: Vec<Locker> = ask(call, "/lockers")?;
        Ok(all
            .into_iter()
            .map(|l| StoreKey::new(l.number, l.label))
            .collect())
    }

    fn fetch(&self, call: &Call, number: &str) -> Result<String> {
        ask(call, &format!("/lockers/{number}")).map(|c: Content| c.secret)
    }
}

firstline_plugin::provide! {
    "lockers" => secret_store(Lockers),
}

// These run on your own computer, without Firstline: cargo test.
#[cfg(test)]
mod tests {
    use super::*;
    use firstline_plugin::{Response, json, testing};

    #[test]
    fn fetch() {
        testing::answer(|request| {
            Ok(match request.url.as_str() {
                "https://lockers.example.invalid/lockers/12" => {
                    Response::new(200, r#"{"secret":"open-sesame"}"#)
                }
                _ => Response::new(404, ""),
            })
        });
        let call = testing::call(&[("address", json!("https://lockers.example.invalid"))]);
        assert_eq!(Lockers.fetch(&call, "12").unwrap(), "open-sesame");
        let refused = Lockers.fetch(&call, "13").unwrap_err();
        assert_eq!(refused.to_string(), "it has no locker with this number");
    }
}
```

```sh
rustup target add wasm32-wasip1
cargo build --release --target wasm32-wasip1
cp target/wasm32-wasip1/release/lockers.wasm main.wasm
```

That's 0.2 MB, and Firstline takes up to 20. It needs Rust 1.92 or later.

## What to know

- `provide!` names each kind in the plugin's file, with `secret_store`, `channel`, `source` or `tools`.
- Before each call the kit checks that the kinds and this kind's tools match the plugin's file, even for “Test”.
- `call.text("address")` is a setting. A secret isn't given to the code unless the plugin's file says `read: true`, because Firstline adds it to the request.
- `say` and `problem` make an error that's for people. **Any other error counts as a mistake in the plugin**, a panic too, and only the plugin's own page shows its text.
- `call.remember` keeps a sign-in token for the next call. `recall` can find an old one or nothing.
- Check for NaN and infinity first, because `serde_json` turns both into `null`.
- In a channel, exactly one request says `delivers()`: the one that hands the page over. `delivers_if` is for services that say no with a 200.
- What's put into an address goes through `escape`, unless its field allows only letters and digits. `form` does that by itself.
- A store call has 10 seconds in all, including requests. A channel call has 30 seconds in all, with 20 seconds for the code. A source has 2 seconds and can't send requests. A tool call has 2 minutes.
- Within that time a call can send up to 100 requests, each with at most 10 seconds. It has 2 seconds of calculating between requests and 64 MB of memory.

A library that opens connections itself doesn't work in a module. One for calculating usually does.

## Tests

`cargo test` runs on your own computer, without Firstline, as above. `testing::answer` says what the service answers, and `testing::call` makes a call.

For tools, list each name once with the method that runs it. In a test, give the call its arguments and call that method directly.

```rust
use firstline_plugin::{Call, Result, Tool, Tools, Value, json};

struct Doors;

impl Doors {
    fn open(&self, call: &Call) -> Result<Value> {
        let door: Value = call.arguments()?;
        Ok(json!({"opened": door["name"]}))
    }
}

impl Tools for Doors {
    fn check(&self, _: &Call) -> Result<()> {
        Ok(())
    }

    fn tools(&self) -> &'static [Tool<Self>] {
        &[("open", Self::open)]
    }
}

firstline_plugin::provide! {
    "doors" => tools(Doors),
}

#[test]
fn open() {
    use firstline_plugin::testing;

    let call = testing::call(&[]).with_arguments(json!({"name": "front"}));
    assert_eq!(Doors.open(&call).unwrap(), json!({"opened": "front"}));
}
```
