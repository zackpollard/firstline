use crate::host;
use crate::problem::{Error, Result, Wire};
use serde::de::DeserializeOwned;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use serde_json::value::{RawValue, to_raw_value};
use std::cell::RefCell;
use std::collections::HashMap;
use std::fmt::Display;

/// One call from Firstline, with what somebody entered for this store, channel or set of tools. Nothing in
/// memory is sure to be there at the next one, but for what [`Call::remember`] keeps.
#[derive(Default)]
pub struct Call {
    pub(crate) task: Task,
    pub(crate) body: Vec<u8>,
    pub(crate) kept: RefCell<Option<Box<RawValue>>>,
}

/// What a call begins with.
#[derive(Default, Deserialize)]
#[serde(default)]
pub(crate) struct Task {
    pub(crate) kind: String,
    #[serde(rename = "fn")]
    pub(crate) function: String,
    pub(crate) kinds: Option<Vec<String>>,
    pub(crate) tools: Option<Vec<String>>,
    pub(crate) settings: HashMap<String, Value>,
    /// Secrets that Firstline fills in by itself.
    pub(crate) unread: Vec<String>,
    pub(crate) state: Option<Box<RawValue>>,
    #[serde(rename = "in")]
    pub(crate) input: Option<Box<RawValue>>,
}

impl Call {
    #[track_caller]
    fn setting<'a, T>(
        &'a self,
        name: &str,
        what: &str,
        read: fn(&'a Value) -> Option<T>,
    ) -> Option<T> {
        match self.task.settings.get(name) {
            Some(Value::Null) => None,
            Some(v) => Some(read(v).unwrap_or_else(|| panic!("the field {name:?} isn't {what}"))),
            None if self.task.unread.iter().any(|u| u == name) => {
                panic!(
                    r#"the code isn't given {name:?}. "network" says where Firstline adds it, and with "read: true" the code gets it"#
                )
            }
            None => panic!("there's no field {name:?}"),
        }
    }

    /// A setting that's text, a secret or an address. It's "" if nobody entered one. A name that no field has
    /// is a mistake, and so is a secret without "read: true".
    #[track_caller]
    pub fn text(&self, name: &str) -> &str {
        self.setting(name, "text", Value::as_str)
            .unwrap_or_default()
    }

    /// A setting that's a number, and 0 if nobody entered one.
    #[track_caller]
    pub fn number(&self, name: &str) -> f64 {
        self.setting(name, "a number", Value::as_f64)
            .unwrap_or_default()
    }

    /// A setting that's true or false.
    #[track_caller]
    pub fn bool(&self, name: &str) -> bool {
        self.setting(name, "true or false", Value::as_bool)
            .unwrap_or_default()
    }

    /// What an earlier call remembered, if there's anything that fits. It can be old or gone at any call, so a
    /// token from here may be refused.
    pub fn recall<T: DeserializeOwned>(&self) -> Option<T> {
        let kept = self.kept.borrow();
        let state = kept.as_ref().or(self.task.state.as_ref())?.get();
        serde_json::from_str(state).ok().filter(|_| state != "{}")
    }

    /// Keeps a struct or a map for the next call, up to 64 KB of JSON. It's for a sign-in token, and replaces
    /// what was there. A source can't remember anything.
    pub fn remember(&self, v: &impl Serialize) -> Result<()> {
        let raw = to_raw_value(v)?;
        if !raw.get().starts_with('{') {
            return Err(Error::Mistake("remember takes a struct or a map".into()));
        }
        *self.kept.borrow_mut() = Some(raw);
        Ok(())
    }

    pub(crate) fn remembered(&self) -> bool {
        self.kept.borrow().is_some()
    }

    /// A tool's arguments, which match the schema in the plugin's file.
    pub fn arguments<T: DeserializeOwned>(&self) -> Result<T> {
        self.input()
    }

    pub(crate) fn input<T: DeserializeOwned>(&self) -> Result<T> {
        Ok(serde_json::from_str(
            self.task.input.as_ref().map_or("null", |i| i.get()),
        )?)
    }

    #[doc(hidden)]
    pub fn kind(&self, kinds: &[&str]) -> Result<&str> {
        same(kinds.to_vec(), self.task.kinds.as_deref(), None)?;
        Ok(&self.task.kind)
    }

    pub(crate) fn missing(&self) -> Error {
        Error::Mistake(format!(
            "{} has no function {}",
            self.task.kind, self.task.function
        ))
    }
}

/// Older versions of Firstline leave out the lists, but a name still can't occur twice.
pub(crate) fn same(mut got: Vec<&str>, want: Option<&[String]>, kind: Option<&str>) -> Result<()> {
    got.sort_unstable();
    if let Some(pair) = got.windows(2).find(|p| p[0] == p[1]) {
        let name = pair[0];
        return Err(Error::Mistake(match kind {
            Some(k) => format!("{k} has the tool {name} twice"),
            None => format!("the kind {name} is provided twice"),
        }));
    }
    let Some(want) = want else { return Ok(()) };
    let mut want: Vec<_> = want.iter().map(String::as_str).collect();
    want.sort_unstable();
    if got == want {
        return Ok(());
    }
    if let Some(pair) = want.windows(2).find(|p| p[0] == p[1]) {
        let what = if kind.is_some() { "tool" } else { "kind" };
        return Err(Error::Mistake(format!(
            "this plugin's file has the {what} {} twice",
            pair[0]
        )));
    }
    let wrong = if let Some(name) = got.iter().find(|n| want.binary_search(n).is_err()) {
        match kind {
            Some(k) => format!("{k} has tool {name}"),
            None => format!("the module provides {name}"),
        }
    } else if let Some(name) = want.iter().find(|n| got.binary_search(n).is_err()) {
        match kind {
            Some(k) => format!("{k} has no tool {name}"),
            None => format!("the module doesn't provide {name}"),
        }
    } else {
        return Ok(());
    };
    let names = if want.is_empty() {
        "none".into()
    } else {
        want.join(", ")
    };
    Err(Error::Mistake(format!(
        "{wrong}, and this plugin's file has {names}"
    )))
}

/// Writes a line to the plugin's own page. Firstline keeps up to 64 KB per call.
pub fn log(line: impl Display) {
    let line = line.to_string();
    host::say(
        &Said {
            op: "log",
            text: Some(&line[..line.floor_char_boundary(64 << 10)]),
            ..Said::default()
        },
        &[],
    );
}

/// What a module can say, by its `op`.
#[derive(Default, Serialize)]
pub(crate) struct Said<'a> {
    pub(crate) op: &'a str,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(crate) method: Option<&'a str>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(crate) url: Option<&'a str>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(crate) headers: Option<&'a HashMap<String, String>>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(crate) delivers: Option<&'a Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(crate) text: Option<&'a str>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(crate) state: Option<Box<RawValue>>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(crate) problem: Option<Wire>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(crate) crash: Option<String>,
}

/// JSON, or nothing.
pub(crate) type Returned = Result<Vec<u8>>;

pub(crate) fn returned(v: &impl Serialize) -> Returned {
    Ok(serde_json::to_vec(v)?)
}

pub fn unknown(kind: &str) -> Returned {
    Err(Error::Mistake(format!("the module doesn't provide {kind}")))
}

/// Does one call, and says how it ends.
pub fn firstline(head: usize, body: usize, route: fn(&Call) -> Returned) {
    host::begin();
    let (head, body) = host::take(head, body);
    let (said, out) = serve(&head, body, route);
    host::say(&said, &out);
}

pub(crate) fn serve(
    head: &[u8],
    body: Vec<u8>,
    route: fn(&Call) -> Returned,
) -> (Said<'static>, Vec<u8>) {
    let done = Said {
        op: "done",
        ..Said::default()
    };
    let crash = |mut text: String| {
        if text.is_empty() {
            text = "it failed with an error that has no text".into();
        }
        text.truncate(text.floor_char_boundary(4 << 10));
        (
            Said {
                op: "done",
                crash: Some(text),
                ..Said::default()
            },
            vec![],
        )
    };
    let task = match serde_json::from_slice(head) {
        Ok(task) => task,
        Err(e) => return crash(e.to_string()),
    };
    let call = Call {
        task,
        body,
        ..Call::default()
    };
    let out = route(&call);
    // A token from this call is good for the next one, also when it ended with a problem.
    let state = call.kept.take();
    match out {
        Ok(out) => (Said { state, ..done }, out),
        Err(Error::Problem(p)) => match p.wrong() {
            Some(wrong) => crash(wrong),
            None => (
                Said {
                    state,
                    problem: Some(p.wire()),
                    ..done
                },
                vec![],
            ),
        },
        Err(Error::Mistake(text)) => crash(text),
    }
}
