//! For [Firstline](https://github.com/zackpollard/firstline) plugins that are written in Rust. A plugin
//! calculates, and asks Firstline for requests to the addresses in its file. It has no files, sockets or
//! programs.
//!
//! Name what the plugin's file provides with [`provide!`], in a library of the type `cdylib`, and build
//! with `cargo build --release --target wasm32-wasip1`.

#[cfg(all(
    target_family = "wasm",
    not(all(target_os = "wasi", target_env = "p1"))
))]
compile_error!("Firstline needs wasm32-wasip1. Add it with `rustup target add wasm32-wasip1`.");

mod call;
mod families;
mod fetch;
mod problem;

#[cfg(target_family = "wasm")]
mod module;
#[cfg(target_family = "wasm")]
use module as host;
#[cfg(not(target_family = "wasm"))]
pub mod testing;
#[cfg(not(target_family = "wasm"))]
use testing as host;

pub use call::{Call, log};
pub use families::{
    Channel, Message, Page, SecretStore, Sent, Signal, Source, StoreKey, Tool, Tools,
};
pub use fetch::{ANY_OTHER, Request, Response, escape, get, post, request};
pub use problem::{Error, Kind, Problem, Result, problem, say};
pub use serde_json::{Value, json};

/// Names what the module provides, by the kinds in the plugin's file. Each has the function of its family:
/// `secret_store`, `channel`, `source` or `tools`. Name each kind exactly once. The kit checks the names
/// against the plugin's file before each call.
///
/// ```ignore
/// firstline_plugin::provide! {
///     "lockers" => secret_store(Lockers),
/// }
/// ```
#[macro_export]
macro_rules! provide {
    ($($kind:literal => $family:ident($provider:expr)),+ $(,)?) => {
        #[unsafe(no_mangle)]
        pub extern "C" fn firstline(head: usize, body: usize) {
            $crate::run::firstline(head, body, |call| match call.kind(&[$($kind),+])? {
                $($kind => $crate::run::$family(&$provider, call),)+
                kind => $crate::run::unknown(kind),
            })
        }
    };
}

/// What [`provide!`] makes calls of. Nobody else needs it.
#[doc(hidden)]
pub mod run {
    pub use crate::call::{firstline, unknown};
    pub use crate::families::{channel, secret_store, source, tools};
}

#[cfg(test)]
mod tests;
