//! The way out of a module.

use crate::call::Said;
use crate::fetch::{Heard, Request, Response};
use crate::problem::Result;

mod firstline_1 {
    #[link(wasm_import_module = "firstline_1")]
    unsafe extern "C" {
        pub fn call(
            head: *const u8,
            head_length: usize,
            body: *const u8,
            body_length: usize,
        ) -> u64;
        pub fn take(head: *mut u8, body: *mut u8);
    }
}

/// What a module prints before it ends is what the plugin's page says about the crash. By itself Rust adds a
/// thread there and a variable of the environment, and a module has neither.
pub(crate) fn begin() {
    std::panic::set_hook(Box::new(|info| eprintln!("{info}")));
}

pub(crate) fn take(head: usize, body: usize) -> (Vec<u8>, Vec<u8>) {
    let (mut h, mut b) = (vec![0; head], vec![0; body]);
    // Firstline fills exactly the lengths that it announced.
    unsafe { firstline_1::take(h.as_mut_ptr(), b.as_mut_ptr()) };
    (h, b)
}

/// Tells Firstline something, and returns the lengths of its answer. Only a request has one.
pub(crate) fn say(said: &Said, body: &[u8]) -> u64 {
    let head = serde_json::to_vec(said).expect("nothing in it can't be JSON");
    // Firstline only reads from both while this call lasts.
    unsafe { firstline_1::call(head.as_ptr(), head.len(), body.as_ptr(), body.len()) }
}

pub(crate) fn fetch(r: Request) -> Result<Response> {
    let lengths = say(
        &Said {
            op: "http",
            method: Some(&r.method),
            url: Some(&r.url),
            headers: Some(&r.headers).filter(|h| !h.is_empty()),
            delivers: r.delivers.as_ref(),
            ..Said::default()
        },
        &r.body,
    );
    let (head, body) = take((lengths >> 32) as usize, lengths as u32 as usize);
    let heard: Heard =
        serde_json::from_slice(&head).expect("Firstline's answer isn't in the format");
    heard.response(body)
}
