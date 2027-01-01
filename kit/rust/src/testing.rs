//! For an author's own tests, which run on their computer and without Firstline: `cargo test`. It isn't there
//! in a module.

use crate::call::{Call, Said, Task};
use crate::fetch::{Request, Response};
use crate::problem::{Error, Result};
use serde_json::Value;
use std::cell::RefCell;

type Service = Box<dyn Fn(&Request) -> Result<Response>>;

thread_local!(static SERVICE: RefCell<Option<Service>> = const { RefCell::new(None) });

/// Says what the services answer from here on, in this test. An error stands for a problem that Firstline
/// makes, such as [`Kind::Timeout`](crate::Kind::Timeout).
pub fn answer(service: impl Fn(&Request) -> Result<Response> + 'static) {
    SERVICE.set(Some(Box::new(service)));
}

/// Makes a call with these settings, by the names in the plugin's file. One that's empty is `Value::Null`.
pub fn call(settings: &[(&str, Value)]) -> Call {
    let settings = settings
        .iter()
        .map(|(name, value)| (name.to_string(), value.clone()))
        .collect();
    Call {
        task: Task {
            settings,
            ..Task::default()
        },
        ..Call::default()
    }
}

impl Call {
    /// Gives a tool its arguments in a test.
    pub fn with_arguments(mut self, arguments: Value) -> Self {
        self.task.input = Some(serde_json::value::to_raw_value(&arguments).unwrap());
        self
    }
}

pub(crate) fn begin() {}

pub(crate) fn take(_: usize, _: usize) -> (Vec<u8>, Vec<u8>) {
    unreachable!("only Firstline calls a module")
}

pub(crate) fn say(said: &Said, _: &[u8]) {
    if let Some(line) = said.text {
        eprintln!("{line}");
    }
}

pub(crate) fn fetch(r: Request) -> Result<Response> {
    SERVICE.with_borrow(|service| {
        let service = service.as_ref().expect(
            "there's no Firstline here to ask. Set testing::answer to what the service says",
        );
        match service(&r) {
            Ok(mut answer) => {
                answer.headers = answer
                    .headers
                    .into_iter()
                    .map(|(name, value)| (name.to_ascii_lowercase(), value))
                    .collect();
                Ok(answer)
            }
            Err(Error::Problem(p)) => Err(crate::problem::ours(p.kind, p.text)),
            Err(Error::Mistake(text)) => {
                panic!("Firstline answers with a problem, and not with a mistake: {text}")
            }
        }
    })
}
