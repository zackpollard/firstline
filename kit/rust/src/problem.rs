use serde::{Deserialize, Serialize};
use std::fmt;
use std::time::Duration;

/// What sort of problem it is.
#[derive(Clone, Debug, PartialEq)]
#[non_exhaustive]
pub enum Kind {
    /// A sentence for people, and nothing more.
    Other,
    /// The setting with this name is wrong.
    Invalid(String),
    /// A service said no with the status `code`. It wants to be left alone for `after`, up to a day.
    /// [`Response::expect`](crate::Response::expect) makes these.
    Status { code: u16, after: Duration },
    /// The service doesn't take this page, and won't if it's sent again.
    Refused,
    /// Nobody gets pages this way any more. It switches the channel off.
    Expired,
    /// Nobody can tell whether the page arrived.
    Uncertain,
    /// The conversation is gone.
    NoThread,

    /// The address is in a network that this plugin can't reach. This and the next three come out of a
    /// request, and a plugin can't make one.
    Private,
    /// The answer took longer than 10 seconds.
    Timeout,
    /// There was no answer, or it broke off.
    Unreachable,
    /// The answer has more than 2 MB.
    TooLarge,
    /// A newer Firstline said this, and this crate doesn't know it.
    Unknown(String),
}

/// Something to say to a person.
#[derive(Clone, Debug, PartialEq)]
pub struct Problem {
    pub kind: Kind,
    pub text: String,
    /// Firstline or this crate made it, so nobody takes it for the author's words.
    ours: bool,
}

/// Why a function failed. Whatever isn't a [`Problem`] is a mistake in the plugin: its text goes to the
/// plugin's own page, and people only read that there's a mistake. `?` makes one of every other error.
#[derive(Debug)]
pub enum Error {
    Problem(Problem),
    Mistake(String),
}

pub type Result<T, E = Error> = std::result::Result<T, E>;

impl<E: std::error::Error> From<E> for Error {
    fn from(e: E) -> Self {
        Error::Mistake(e.to_string())
    }
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.write_str(match self {
            Error::Problem(p) => &p.text,
            Error::Mistake(text) => text,
        })
    }
}

/// Makes a problem of a sentence.
pub fn say(text: impl Into<String>) -> Error {
    problem(Kind::Other, text)
}

/// Makes a problem of a certain kind.
pub fn problem(kind: Kind, text: impl Into<String>) -> Error {
    let text = text.into();
    Error::Problem(Problem {
        kind,
        text,
        ours: false,
    })
}

pub(crate) fn ours(kind: Kind, text: impl Into<String>) -> Error {
    let text = text.into();
    Error::Problem(Problem {
        kind,
        text,
        ours: true,
    })
}

/// A problem on its way to Firstline or back.
#[derive(Debug, Default, Deserialize, Serialize)]
#[serde(default)]
pub(crate) struct Wire {
    #[serde(skip_serializing_if = "String::is_empty")]
    kind: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    field: String,
    text: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    code: Option<u16>,
    #[serde(skip_serializing_if = "Option::is_none")]
    after: Option<u64>,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    ours: bool,
}

const DAY: u64 = 24 * 60 * 60;

impl Problem {
    /// Says what's the matter with a problem that an author made.
    pub(crate) fn wrong(&self) -> Option<String> {
        match &self.kind {
            _ if self.ours => None,
            _ if self.text.is_empty() => Some("a problem needs a text".into()),
            Kind::Private
            | Kind::Timeout
            | Kind::Unreachable
            | Kind::TooLarge
            | Kind::Unknown(_) => {
                let kind = self.clone().wire().kind;
                Some(format!(
                    "a problem can't have the kind {kind:?}, because only Firstline makes those"
                ))
            }
            Kind::Invalid(field) if field.is_empty() => Some(
                "a problem of the kind Invalid needs the name of the setting that's wrong".into(),
            ),
            Kind::Status { code, .. } if !(100..1000).contains(code) => {
                Some("a problem's code has to be a status such as 429".into())
            }
            _ => None,
        }
    }

    pub(crate) fn wire(self) -> Wire {
        let mut w = Wire {
            text: self.text,
            ours: self.ours,
            ..Wire::default()
        };
        w.kind = match self.kind {
            Kind::Other => "other",
            Kind::Invalid(field) => {
                w.field = field;
                "invalid"
            }
            Kind::Status { code, after } => {
                w.code = Some(code);
                w.after = Some(seconds(after)).filter(|n| *n > 0);
                "status"
            }
            Kind::Refused => "refused",
            Kind::Expired => "expired",
            Kind::Uncertain => "uncertain",
            Kind::NoThread => "no_thread",
            Kind::Private => "private",
            Kind::Timeout => "timeout",
            Kind::Unreachable => "unreachable",
            Kind::TooLarge => "too_large",
            Kind::Unknown(ref kind) => kind,
        }
        .into();
        // A whole answer can be too big for the head even before JSON escapes it.
        w.text.truncate(w.text.floor_char_boundary(2 << 10));
        w.field.truncate(w.field.floor_char_boundary(64));
        w
    }
}

impl Wire {
    /// A problem that came from Firstline.
    pub(crate) fn theirs(self) -> Error {
        let kind = match self.kind.as_str() {
            "" | "other" => Kind::Other,
            "invalid" => Kind::Invalid(self.field),
            "status" => Kind::Status {
                code: self.code.unwrap_or_default(),
                after: Duration::from_secs(self.after.unwrap_or_default()),
            },
            "refused" => Kind::Refused,
            "expired" => Kind::Expired,
            "uncertain" => Kind::Uncertain,
            "no_thread" => Kind::NoThread,
            "private" => Kind::Private,
            "timeout" => Kind::Timeout,
            "unreachable" => Kind::Unreachable,
            "too_large" => Kind::TooLarge,
            _ => Kind::Unknown(self.kind),
        };
        ours(kind, self.text)
    }
}

/// Whole seconds, rounded up so that nobody comes back too early, and at most a day.
pub(crate) fn seconds(after: Duration) -> u64 {
    (after.as_secs() + u64::from(after.subsec_nanos() > 0)).min(DAY)
}
