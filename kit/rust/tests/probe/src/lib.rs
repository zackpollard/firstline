//! The parts of the kit that the example doesn't need, for the test of its modules in internal/plugin/kits.
//! kit/go/internal/probe does the same, word for word.

use firstline_plugin::{
    ANY_OTHER, Call, Channel, Kind, Message, Page, Response, Result, SecretStore, Sent, Signal,
    Source, StoreKey, Tool, Tools, Value, get, json, log, post, problem, request, say,
};
use serde::{Deserialize, Serialize};
use std::time::Duration;

/// Signs in once and keeps the token.
struct Store;

#[derive(Deserialize, Serialize)]
struct Session {
    token: String,
}

fn server(call: &Call, path: &str) -> String {
    call.text("server").to_string() + path
}

impl Store {
    fn get(&self, call: &Call, path: &str) -> Result<Response> {
        let session = match call.recall::<Session>() {
            Some(session) => session,
            None => {
                let new = post(server(call, "/login")).json(&json!({"user": "a<b"}));
                let session = new.send()?.expect(&[])?.json()?;
                call.remember(&session)?;
                session
            }
        };
        let answer = get(server(call, path))
            .header("X-Token", session.token)
            .send()?;
        answer.expect(&[(404, "it isn't there"), (ANY_OTHER, "it's out of order")])
    }
}

impl SecretStore for Store {
    fn check(&self, call: &Call) -> Result<()> {
        self.get(call, "/me").map(|_| ())
    }

    fn list(&self, _: &Call) -> Result<Vec<StoreKey>> {
        Ok(vec![])
    }

    fn fetch(&self, call: &Call, key: &str) -> Result<String> {
        self.get(call, &format!("/secrets/{key}"))?.text()
    }
}

struct Ring;

#[derive(Deserialize)]
struct Rung {
    id: Option<String>,
}

impl Channel for Ring {
    fn send(&self, call: &Call, page: Page) -> Result<Sent> {
        let year: i32 = page.since.get(..4).unwrap_or("1").parse()?;
        let loud = page.urgent && !page.r#final;
        let rung: Rung = post(server(call, "/ring"))
            .json(&json!({"text": page.text, "id": page.id, "loud": loud, "ack": page.ack_url, "year": year}))
            .delivers_if(json!({"code": 0, "at": {"desk": "north"}}))
            .send()?
            .expect(&[])?
            .json()?;
        Ok(rung.id.map(Sent::new).unwrap_or_default())
    }
}

struct Mail;

impl Source for Mail {
    fn parse(&self, _: &Call, message: Message) -> Result<Vec<Signal>> {
        let text = String::from_utf8(message.body)?;
        Ok(match text.as_str() {
            "nothing" => vec![],
            "alive" => vec![Signal {
                heartbeat: true,
                ..Signal::default()
            }],
            "" => return Err(say("the message is empty")),
            _ => vec![
                Signal {
                    key: message.headers["x-key"].clone(),
                    state: "firing".into(),
                    name: "Door".into(),
                    summary: text.clone(),
                    url: "https://example.com/door".into(),
                    labels: [("floor".into(), "2".into())].into(),
                    changed_at: "2026-12-24T10:00:00Z".into(),
                    impact: "degraded".into(),
                    payload: text,
                    secret_key: true,
                    ..Signal::default()
                },
                Signal {
                    key: "b".into(),
                    state: "ok".into(),
                    ..Signal::default()
                },
            ],
        })
    }
}

struct Doors;

#[derive(Deserialize)]
struct Door {
    name: String,
}

impl Doors {
    fn open(&self, call: &Call) -> Result<Value> {
        Ok(json!({"opened": call.arguments::<Door>()?.name}))
    }

    fn echo(&self, call: &Call) -> Result<Value> {
        let body: Vec<u8> = (0..=255).collect();
        let new = request("PUT", server(call, "/echo"))
            .body(body)
            .header("X-Way", "up");
        let r = new.send()?;
        let (method, way) = (r.header("X-Method"), r.header("X-Way"));
        Ok(json!([
            r.status,
            r.body.len(),
            method,
            way,
            r.body[255],
            r.cookies,
            r.after.as_secs()
        ]))
    }
}

impl Tools for Doors {
    fn check(&self, call: &Call) -> Result<()> {
        get(server(call, "/me")).send()?.expect(&[]).map(|_| ())
    }

    fn tools(&self) -> &'static [Tool<Self>] {
        &[
            ("open", Self::open),
            ("text", |_, _| Ok("just <text>".into())),
            ("none", |_, _| Ok(Value::Null)),
            ("settings", |_, call| {
                Ok(json!([
                    call.number("floor") as u8,
                    call.bool("loud"),
                    call.text("empty"),
                    call.number("empty") as u8,
                    call.bool("empty")
                ]))
            }),
            ("typo", |_, call| Ok(call.text("sever").into())),
            ("unread", |_, call| Ok(call.text("token").into())),
            ("type", |_, call| Ok(call.text("floor").into())),
            ("log", |_, _| {
                log("a line");
                log("and another");
                Ok("".into())
            }),
            ("long", |_, call| {
                let text = "a".to_string() + &"🚪".repeat(300_000);
                match call.arguments::<String>()?.as_str() {
                    "log" => log(text),
                    "problem" => return Err(say(text)),
                    _ => return Err(firstline_plugin::Error::Mistake(text)),
                }
                Ok("ok".into())
            }),
            ("broken", |_, _| {
                Err(std::io::Error::other("the hinge is broken").into())
            }),
            ("invalid", |_, _| {
                Err(problem(Kind::Invalid("server".into()), "there's no door"))
            }),
            ("later", |_, _| {
                let after = Duration::from_millis(1500);
                Err(problem(Kind::Status { code: 429, after }, "it's busy"))
            }),
            ("mismatch", |_, _| {
                let after = Duration::ZERO;
                Err(problem(Kind::Status { code: 0, after }, "it's busy"))
            }),
            ("pretend", |_, _| {
                Err(problem(Kind::Timeout, "it took too long"))
            }),
            ("away", |_, call| {
                get(server(call, "/away")).send().map(|r| r.status.into())
            }),
            ("elsewhere", |_, _| {
                let _ = get("https://example.org/").send();
                Ok("it went on".into())
            }),
            ("empty", |_, _| {
                log("");
                get("").send().map(|r| r.status.into())
            }),
            ("html", |_, call| {
                get(server(call, "/html")).send()?.expect(&[])?.json()
            }),
            ("shape", |_, call| {
                Ok(get(server(call, "/list"))
                    .send()?
                    .json::<Door>()?
                    .name
                    .into())
            }),
            ("echo", Self::echo),
            ("form", |_, call| {
                Ok(post(server(call, "/echo"))
                    .form(&[("a b", "ä&=/")])
                    .send()?
                    .text()?
                    .into())
            }),
            ("large", |_, _| Ok("<".repeat(1 << 20).into())),
        ]
    }
}

firstline_plugin::provide! {
    "store" => secret_store(Store),
    "ring" => channel(Ring),
    "mail" => source(Mail),
    "doors" => tools(Doors),
}

#[test]
fn open() {
    use firstline_plugin::testing;

    let call = testing::call(&[]).with_arguments(json!({"name": "front"}));
    assert_eq!(Doors.open(&call).unwrap(), json!({"opened": "front"}));
}
