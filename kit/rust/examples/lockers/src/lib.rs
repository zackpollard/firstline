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
