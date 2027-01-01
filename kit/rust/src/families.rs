use crate::call::{Call, Returned, returned, same};
use crate::problem::{Error, Result};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::collections::HashMap;

/// Reads secrets from a place where people keep them. Each call has 10 seconds in all, including requests.
pub trait SecretStore {
    /// For "Test login", and fails if the settings don't work. At least one of its requests has to get a
    /// status from 200 to 299.
    fn check(&self, call: &Call) -> Result<()>;
    /// What there is to choose from, without any value.
    fn list(&self, call: &Call) -> Result<Vec<StoreKey>>;
    /// The value of one secret. "" means that the store has none or doesn't show it.
    fn fetch(&self, call: &Call, key: &str) -> Result<String>;
}

/// One secret that a store has.
#[derive(Clone, Debug, Default, PartialEq, Serialize)]
#[non_exhaustive]
pub struct StoreKey {
    /// What somebody enters for the secret, or how the keys in a folder begin.
    pub key: String,
    /// What people call it, if the key doesn't say that.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub name: Option<String>,
}

impl StoreKey {
    pub fn new(key: impl Into<String>, name: Option<String>) -> Self {
        StoreKey {
            key: key.into(),
            name,
        }
    }
}

pub fn secret_store(p: &impl SecretStore, c: &Call) -> Returned {
    match c.task.function.as_str() {
        "check" => nothing(p.check(c)),
        "list" => returned(&p.list(c)?),
        "fetch" => returned(&p.fetch(c, &c.input::<String>()?)?),
        _ => Err(c.missing()),
    }
}

fn nothing(r: Result<()>) -> Returned {
    r.map(|()| vec![])
}

/// Sends pages. A call has 30 seconds in all, with 20 seconds for the code.
/// The request that hands the page over can use the time left in the whole call.
pub trait Channel {
    /// Hands over one page. Exactly one of its requests says that it delivers.
    fn send(&self, call: &Call, page: Page) -> Result<Sent>;
}

/// One message to one person.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default, rename_all = "camelCase")]
#[non_exhaustive]
pub struct Page {
    /// The same for each attempt at this delivery, and new for every other one.
    pub id: String,
    /// One line, up to 200 characters.
    pub title: String,
    /// The details, as long as they are.
    pub body: String,
    /// All of it with its links. It always fits what the plugin's file says under `longest`.
    pub text: String,
    /// The incident's room.
    pub url: String,
    /// Opens a page that acknowledges. "" when there's nothing to acknowledge.
    pub ack_url: String,
    /// Whether it should wake somebody.
    pub urgent: bool,
    /// Nobody has to respond, as with a test message.
    pub r#final: bool,
    /// The action that waits for approval.
    pub asks: String,
    /// minor, major or critical, and "" for a test message.
    pub severity: String,
    /// triggered, investigating, identified, monitoring or resolved, and "" for a test message.
    pub status: String,
    /// The status as people read it.
    pub state: String,
    /// When the incident began, such as 2026-12-24T10:00:00Z. "" for a test message.
    pub since: String,
}

/// What became of a page.
#[derive(Clone, Debug, Default, PartialEq, Serialize)]
#[non_exhaustive]
pub struct Sent {
    /// What the service calls the message, for its log.
    #[serde(rename = "ref", skip_serializing_if = "Option::is_none")]
    pub reference: Option<String>,
}

impl Sent {
    pub fn new(reference: impl Into<String>) -> Self {
        Sent {
            reference: Some(reference.into()),
        }
    }
}

pub fn channel(p: &impl Channel, c: &Call) -> Returned {
    match c.task.function.as_str() {
        "send" => returned(&p.send(c, c.input()?)?),
        _ => Err(c.missing()),
    }
}

/// Reads the alerts that another tool sends. A call has 2 seconds.
/// A source can't send requests and has no settings.
pub trait Source {
    /// What one message says. An empty list means that nothing in it is for Firstline.
    fn parse(&self, call: &Call, message: Message) -> Result<Vec<Signal>>;
}

/// What somebody sent to a source.
#[derive(Clone, Debug, Default, Deserialize, PartialEq)]
#[serde(default)]
#[non_exhaustive]
pub struct Message {
    /// The ones that the plugin's file asks for, in lower case.
    pub headers: HashMap<String, String>,
    /// Exactly as it arrived, up to 1 MiB.
    #[serde(skip)]
    pub body: Vec<u8>,
}

/// What one alert says. What's empty is left out. End one with `..Signal::default()`, because it can get more
/// fields.
#[derive(Clone, Debug, Default, PartialEq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Signal {
    /// Which alert it is, up to 1,024 bytes. Only a heartbeat needs none.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub key: String,
    /// firing, ok or unknown. Only a heartbeat needs none.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub state: String,
    /// What people call it. The key, if it's left out.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub name: String,
    /// What's wrong, in a sentence.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub summary: String,
    /// Where to see more.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub url: String,
    /// Anything that check rules can go by.
    #[serde(skip_serializing_if = "HashMap::is_empty")]
    pub labels: HashMap<String, String>,
    /// When this change happened, not when the alert began, such as 2026-12-24T10:00:00Z.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub changed_at: String,
    /// degraded or none. An outage, if it's left out.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub impact: String,
    /// It says only that the sender works, and is no alert.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub heartbeat: bool,
    /// The part of the message that belongs to this alert. All of it, if it's left out.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub payload: String,
    /// The key opens something, so Firstline keeps only its hash.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub secret_key: bool,
}

pub fn source(p: &impl Source, c: &Call) -> Returned {
    if c.task.function != "parse" {
        return Err(c.missing());
    }
    let message = Message {
        body: c.body.clone(),
        ..c.input()?
    };
    let signals = p.parse(c, message)?;
    match c.remembered() {
        true => Err(Error::Mistake("a source can't remember anything".into())),
        false => returned(&signals),
    }
}

/// A tool's name in the plugin's file and the method that runs it. [`Call::arguments`] has what it's
/// given. It returns text or anything that JSON has, of which the responder sees the first 48 KB.
pub type Tool<T> = (&'static str, fn(&T, &Call) -> Result<Value>);

/// Gives the responder tools. Each call has 2 minutes, including requests.
pub trait Tools {
    /// For "Test", and fails if the settings don't work.
    fn check(&self, call: &Call) -> Result<()>;
    /// List each tool once, as in `&[("open", Self::open)]`. The kit checks the names even for "Test".
    fn tools(&self) -> &'static [Tool<Self>];
}

pub fn tools(p: &(impl Tools + 'static), c: &Call) -> Returned {
    let tools = p.tools();
    same(
        tools.iter().map(|t| t.0).collect(),
        c.task.tools.as_deref(),
        Some(&c.task.kind),
    )?;
    if c.task.function == "check" {
        return nothing(p.check(c));
    }
    let tool = c
        .task
        .function
        .strip_prefix("tools.")
        .ok_or_else(|| c.missing())?;
    let (_, run) = tools
        .iter()
        .find(|t| t.0 == tool)
        .ok_or_else(|| c.missing())?;
    match run(p, c)? {
        Value::Null => Ok(vec![]),
        v => returned(&v),
    }
}
