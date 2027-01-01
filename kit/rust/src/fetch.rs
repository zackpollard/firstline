use crate::host;
use crate::problem::{Kind, Result, Wire, ours};
use serde::de::{DeserializeOwned, IgnoredAny};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::collections::HashMap;
use std::time::Duration;

/// A request to an address that the plugin's file lists under `network`. Firstline adds the login that the
/// file names. A call can send up to 100 requests. Each has up to 10 seconds within the call's time
/// and a body of up to 2 MB. An address that isn't listed or another mistake in the request ends the call.
#[must_use = "it's sent by send()"]
pub struct Request {
    pub method: String,
    pub url: String,
    pub headers: HashMap<String, String>,
    pub body: Vec<u8>,
    /// What a yes looks like, if this request hands a page over.
    pub delivers: Option<Value>,
    /// The Content-Type, unless the code sets one.
    usual: Option<&'static str>,
}

pub fn get(url: impl Into<String>) -> Request {
    request("GET", url)
}

pub fn post(url: impl Into<String>) -> Request {
    request("POST", url)
}

/// Any of GET, HEAD, POST, PUT, PATCH and DELETE.
pub fn request(method: &str, url: impl Into<String>) -> Request {
    Request {
        method: method.into(),
        url: url.into(),
        headers: HashMap::new(),
        body: vec![],
        delivers: None,
        usual: None,
    }
}

impl Request {
    /// Sets a header, once for each name.
    #[track_caller]
    pub fn header(mut self, name: &str, value: impl Into<String>) -> Self {
        assert!(!self.has(name), "the header {name} is there twice");
        self.headers.insert(name.into(), value.into());
        self
    }

    fn has(&self, name: &str) -> bool {
        self.headers
            .keys()
            .any(|have| have.eq_ignore_ascii_case(name))
    }

    pub fn body(mut self, body: impl Into<Vec<u8>>) -> Self {
        self.body = body.into();
        self
    }

    /// Sends this as JSON, with its Content-Type.
    #[track_caller]
    pub fn json(mut self, body: &(impl Serialize + ?Sized)) -> Self {
        self.usual = Some("application/json");
        self.body(serde_json::to_vec(body).expect("the body can't be JSON"))
    }

    /// Sends the fields of a form, with its Content-Type. A name can come more than once.
    pub fn form(mut self, fields: &[(&str, &str)]) -> Self {
        self.usual = Some("application/x-www-form-urlencoded");
        let fields: Vec<_> = fields
            .iter()
            .map(|(name, value)| format!("{}={}", encoded(name, "+"), encoded(value, "+")))
            .collect();
        self.body(fields.join("&"))
    }

    /// Marks the one request that hands a page over. Any status from 200 to 299 is a yes, and Firstline
    /// goes by that, whatever the plugin says afterwards.
    pub fn delivers(mut self) -> Self {
        self.delivers = Some("status".into());
        self
    }

    /// The same for a service that can say no with a 200: a yes has these values in its JSON. They can be
    /// text, numbers, true, false, null or objects of them.
    #[track_caller]
    pub fn delivers_if(mut self, holds: Value) -> Self {
        // Firstline compares no list, and such a page would never count as sent.
        fn plain(v: &Value) -> bool {
            match v {
                Value::Array(_) => false,
                Value::Object(o) => o.values().all(plain),
                _ => true,
            }
        }
        assert!(
            holds.as_object().is_some_and(|o| !o.is_empty()),
            "delivers_if takes an object that says what the answer holds"
        );
        assert!(plain(&holds), "delivers_if can't compare a list");
        self.delivers = Some(json!({ "json": holds }));
        self
    }

    /// Sends it and waits for the answer. It doesn't follow a redirect.
    pub fn send(mut self) -> Result<Response> {
        if let Some(usual) = self.usual.filter(|_| !self.has("Content-Type")) {
            self.headers.insert("Content-Type".into(), usual.into());
        }
        host::fetch(self)
    }
}

/// Encodes a piece of an address, such as a name in its path. For the fields of a form there's
/// [`Request::form`].
pub fn escape(text: &str) -> String {
    encoded(text, "%20")
}

fn encoded(text: &str, space: &str) -> String {
    let mut out = String::with_capacity(text.len());
    for b in text.bytes() {
        match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                out.push(b as char)
            }
            b' ' => out.push_str(space),
            _ => out.push_str(&format!("%{b:02X}")),
        }
    }
    out
}

/// What came back.
#[derive(Clone, Debug, Default)]
#[non_exhaustive]
pub struct Response {
    pub status: u16,
    /// The names are in lower case. [`Response::header`] finds one in any case.
    pub headers: HashMap<String, String>,
    /// What each Set-Cookie said.
    pub cookies: Vec<String>,
    /// How long the service wants to be left alone.
    pub after: Duration,
    pub body: Vec<u8>,
}

/// Stands in [`Response::expect`] for every status that isn't there.
pub const ANY_OTHER: u16 = 0;

impl Response {
    /// For [`testing::answer`](crate::testing::answer).
    pub fn new(status: u16, body: impl Into<Vec<u8>>) -> Self {
        Response {
            status,
            body: body.into(),
            ..Self::default()
        }
    }

    /// Whether the status is from 200 to 299.
    pub fn ok(&self) -> bool {
        (200..300).contains(&self.status)
    }

    /// One header. If it came more than once, that's joined with commas.
    pub fn header(&self, name: &str) -> Option<&str> {
        self.headers
            .get(&name.to_ascii_lowercase())
            .map(String::as_str)
    }

    /// Makes a problem of anything but a status from 200 to 299, with a text for the ones that mean
    /// something. Without one it's "it answered with status 500".
    pub fn expect(self, say: &[(u16, &str)]) -> Result<Self> {
        if self.ok() {
            return Ok(self);
        }
        let find = |status| say.iter().find(|s| s.0 == status).map(|s| s.1.to_string());
        let text = find(self.status)
            .or_else(|| find(ANY_OTHER))
            .unwrap_or_else(|| format!("it answered with status {}", self.status));
        Err(ours(
            Kind::Status {
                code: self.status,
                after: self.after,
            },
            text,
        ))
    }

    /// Reads the answer. One that isn't JSON is a problem. One that's JSON of another shape is a mistake in
    /// the plugin, whose page then says where.
    pub fn json<T: DeserializeOwned>(&self) -> Result<T> {
        let text = String::from_utf8_lossy(&self.body);
        let text = text.strip_prefix('\u{feff}').unwrap_or(&text);
        serde_json::from_str(text).map_err(|e| match serde_json::from_str::<IgnoredAny>(text) {
            Ok(_) => e.into(),
            Err(_) => ours(Kind::Uncertain, "its answer isn't JSON"),
        })
    }

    /// The answer as text. Bytes that aren't any are a problem.
    pub fn text(&self) -> Result<String> {
        String::from_utf8(self.body.clone())
            .map_err(|_| ours(Kind::Uncertain, "its answer isn't text"))
    }
}

/// What Firstline answers.
#[derive(Default, Deserialize)]
#[serde(default)]
pub(crate) struct Heard {
    problem: Option<Wire>,
    status: u16,
    headers: HashMap<String, String>,
    cookies: Vec<String>,
    after: u64,
}

impl Heard {
    #[cfg_attr(not(target_family = "wasm"), allow(dead_code))]
    pub(crate) fn response(self, body: Vec<u8>) -> Result<Response> {
        match self.problem {
            Some(p) => Err(p.theirs()),
            None => Ok(Response {
                status: self.status,
                headers: self.headers,
                cookies: self.cookies,
                after: Duration::from_secs(self.after),
                body,
            }),
        }
    }
}
