use super::*;
use crate::call::{Returned, Said, serve};
use crate::run::{channel, secret_store, source, tools};
use std::collections::BTreeMap;
use std::panic::{AssertUnwindSafe, catch_unwind};
use std::time::Duration;

/// What a function panicked with, which is the text of a crash.
fn panics<T>(f: impl FnOnce() -> T) -> String {
    match catch_unwind(AssertUnwindSafe(f)) {
        Ok(_) => String::new(),
        Err(e) => match e.downcast::<String>() {
            Ok(text) => *text,
            Err(e) => e.downcast_ref::<&str>().unwrap().to_string(),
        },
    }
}

/// A call as Firstline begins it, and what the module says at its end.
fn done(task: Value, body: &str, route: fn(&Call) -> Returned) -> String {
    let (said, out): (Said, _) = serve(task.to_string().as_bytes(), body.into(), route);
    format!(
        "{} {}",
        serde_json::to_string(&said).unwrap(),
        String::from_utf8(out).unwrap()
    )
}

#[test]
fn settings() {
    let call = || {
        let mut c = testing::call(&[
            ("address", json!("https://example.com")),
            ("port", json!(8080)),
            ("loud", json!(true)),
            ("empty", Value::Null),
        ]);
        c.task.unread = vec!["token".into()];
        c
    };
    let c = call();
    assert_eq!(
        (c.text("address"), c.number("port"), c.bool("loud")),
        ("https://example.com", 8080.0, true)
    );
    assert_eq!(
        (c.text("empty"), c.number("empty"), c.bool("empty")),
        ("", 0.0, false)
    );
    assert_eq!(
        panics(|| call().text("house").len()),
        r#"there's no field "house""#
    );
    assert!(panics(|| call().text("token").len()).starts_with(r#"the code isn't given "token""#));
    assert_eq!(
        panics(|| call().text("port").len()),
        r#"the field "port" isn't text"#
    );
    assert_eq!(
        panics(|| call().number("address")),
        r#"the field "address" isn't a number"#
    );
    assert_eq!(
        panics(|| call().bool("port")),
        r#"the field "port" isn't true or false"#
    );
}

#[test]
fn state_fits_or_is_nothing() {
    #[derive(Debug, PartialEq, serde::Deserialize, serde::Serialize)]
    struct Kept {
        #[serde(default)]
        token: String,
    }
    let mut c = testing::call(&[]);
    assert_eq!(c.recall::<Kept>(), None);
    for state in ["{}", r#"{"token":7}"#, r#""text""#, "null"] {
        c.task.state = Some(serde_json::from_str(state).unwrap());
        assert_eq!(c.recall::<Kept>(), None, "{state}");
    }
    c.task.state = Some(serde_json::from_str(r#"{"token":"old"}"#).unwrap());
    assert_eq!(c.recall::<Kept>().unwrap().token, "old");
    c.remember(&Kept {
        token: "new".into(),
    })
    .unwrap();
    assert_eq!(c.recall::<Kept>().unwrap().token, "new");
    assert!(
        c.remember(&"text").is_err()
            && c.remember(&json!([1])).is_err()
            && c.remember(&()).is_err()
    );
}

/// A call that ends with a problem keeps its token, and one with a mistake in it says which.
#[test]
fn how_a_call_ends() {
    fn ending(c: &Call) -> Returned {
        c.remember(&json!({"a": 1}))?;
        let status = |code, after| Kind::Status { code, after };
        Err(match c.input::<u8>()? {
            0 => return crate::call::returned(&"<ok>"),
            1 => say("no"),
            2 => problem(Kind::Invalid("key".into()), "no"),
            3 => problem(status(429, Duration::from_millis(1001)), "no"),
            4 => problem(status(999, Duration::from_secs(200_000)), "no"),
            5 => problem(Kind::NoThread, "no"),
            6 => crate::problem::ours(Kind::Timeout, "no"),
            7 => crate::problem::ours(Kind::Unknown("later".into()), "no"),
            8 => std::io::Error::other("broken").into(),
            9 => Error::Mistake(String::new()),
            10 => say(""),
            11 => problem(Kind::Timeout, "no"),
            12 => problem(Kind::Unknown("odd".into()), "no"),
            13 => problem(Kind::Invalid(String::new()), "no"),
            14 => problem(status(42, Duration::ZERO), "no"),
            _ => c.missing(),
        })
    }
    let end = |rest: &str| format!(r#"{{"op":"done",{rest}}} "#);
    let told = |rest: &str| end(&format!(r#""state":{{"a":1}},"problem":{{{rest}}}"#));
    for (n, want) in [
        r#"{"op":"done","state":{"a":1}} "<ok>""#.into(),
        told(r#""kind":"other","text":"no""#),
        told(r#""kind":"invalid","field":"key","text":"no""#),
        told(r#""kind":"status","text":"no","code":429,"after":2"#),
        told(r#""kind":"status","text":"no","code":999,"after":86400"#),
        told(r#""kind":"no_thread","text":"no""#),
        told(r#""kind":"timeout","text":"no","ours":true"#),
        told(r#""kind":"later","text":"no","ours":true"#),
        end(r#""crash":"broken""#),
        end(r#""crash":"it failed with an error that has no text""#),
        end(r#""crash":"a problem needs a text""#),
        end(r#""crash":"a problem can't have the kind \"timeout\", because only Firstline makes those""#),
        end(r#""crash":"a problem can't have the kind \"odd\", because only Firstline makes those""#),
        end(r#""crash":"a problem of the kind Invalid needs the name of the setting that's wrong""#),
        end(r#""crash":"a problem's code has to be a status such as 429""#),
        end(r#""crash":"x has no function fn""#),
    ]
    .into_iter()
    .enumerate()
    {
        assert_eq!(done(json!({"kind": "x", "fn": "fn", "settings": {}, "in": n, "later": 7}), "", ending), want);
    }
    assert!(done(json!([]), "", ending).contains(r#""crash":"#));
}

#[test]
fn requests() {
    // Sends it to a service that answers with what it got.
    fn sent(r: Request) -> String {
        testing::answer(|r| {
            let mut headers: Vec<_> = r.headers.iter().map(|(k, v)| format!("{k}={v}")).collect();
            headers.sort();
            let body = String::from_utf8_lossy(&r.body);
            Ok(Response::new(
                200,
                format!(
                    "{} {} {headers:?} {body} {:?}",
                    r.method,
                    r.url,
                    r.delivers.as_ref().map(Value::to_string)
                ),
            ))
        });
        r.send().unwrap().text().unwrap()
    }
    assert_eq!(sent(get("u")), "GET u []  None");
    assert_eq!(
        sent(post("u").body("b").header("A", "1").delivers()),
        r#"POST u ["A=1"] b Some("\"status\"")"#
    );
    assert_eq!(
        sent(request("PUT", "u").json(&["<"])),
        r#"PUT u ["Content-Type=application/json"] ["<"] None"#
    );
    for r in [
        post("u").json(&1).header("content-type", "x"),
        post("u").header("content-type", "x").json(&1),
    ] {
        assert_eq!(sent(r), r#"POST u ["content-type=x"] 1 None"#);
    }
    assert_eq!(
        sent(post("u").form(&[("a b", "ä&=/"), ("a b", "~")])),
        r#"POST u ["Content-Type=application/x-www-form-urlencoded"] a+b=%C3%A4%26%3D%2F&a+b=~ None"#
    );
    assert_eq!(escape("a b/../ä?"), "a%20b%2F..%2F%C3%A4%3F");
    assert_eq!(
        sent(get("u").delivers_if(json!({"code": 0, "at": {"a": null}}))),
        r#"GET u []  Some("{\"json\":{\"at\":{\"a\":null},\"code\":0}}")"#
    );
    assert_eq!(
        panics(|| get("u").header("A", "1").header("a", "2")),
        "the header a is there twice"
    );
    for v in [
        json!({}),
        json!("status"),
        json!({"a": [1]}),
        json!({"a": {"b": []}}),
    ] {
        assert_ne!(panics(|| get("u").delivers_if(v)), "");
    }
    // Another thread has no answer from this test.
    let alone = std::thread::spawn(|| panics(|| get("u").send()))
        .join()
        .unwrap();
    assert!(alone.contains("Set testing::answer"), "{alone}");
}

#[test]
fn json_from_a_service() {
    for body in [
        b"{\"name\":\"K\xf6ln\"}".as_slice(),
        "\u{feff}{\"name\":\"K�ln\"}".as_bytes(),
    ] {
        let answer = Response::new(200, body);
        assert_eq!(answer.json::<Value>().unwrap(), json!({"name": "K�ln"}));
        assert_eq!(answer.body, body);
    }
}

#[test]
fn answers_from_a_newer_firstline() {
    use crate::fetch::Heard;
    let heard: Heard = serde_json::from_str(r#"{"status":201,"later":7}"#).unwrap();
    assert_eq!(heard.response(vec![]).unwrap().status, 201);
    let heard: Heard = serde_json::from_str(r#"{"problem":{"text":"no","later":7}}"#).unwrap();
    assert_eq!(heard.response(vec![]).unwrap_err().to_string(), "no");
}

#[test]
fn answers() {
    testing::answer(|r| match r.url.as_str() {
        "slow" => Err(problem(Kind::Timeout, "it took too long")),
        _ => {
            let mut down = Response::new(503, [0xff]);
            down.headers.insert("X-Request-Id".into(), "7".into());
            down.after = Duration::from_secs(90);
            Ok(down)
        }
    });
    let r = get("down").send().unwrap();
    assert_eq!(
        (r.ok(), r.header("X-REQUEST-ID"), r.header("other")),
        (false, Some("7"), None)
    );
    for (say, want) in [
        (&[(404, "gone")][..], "it answered with status 503"),
        (&[(ANY_OTHER, "odd"), (503, "it's down")], "it's down"),
        (&[(404, "gone"), (ANY_OTHER, "odd")], "odd"),
    ] {
        let Err(Error::Problem(p)) = r.clone().expect(say) else {
            panic!("it's fine")
        };
        assert_eq!(p.text, want);
        assert_eq!(
            p.kind,
            Kind::Status {
                code: 503,
                after: Duration::from_secs(90)
            }
        );
        assert_eq!(p.wrong(), None);
    }
    assert_eq!(r.text().unwrap_err().to_string(), "its answer isn't text");
    // It's Firstline's own problem, so the plugin can pass it on.
    let Err(Error::Problem(p)) = get("slow").send() else {
        panic!("it's fine")
    };
    assert_eq!((p.wrong(), p.kind), (None, Kind::Timeout));
}

/// Another shape is the author's mistake, and no JSON at all is the service's.
#[test]
fn json_of_another_shape() {
    #[derive(Debug, serde::Deserialize)]
    struct N {
        #[allow(dead_code)]
        n: u8,
    }
    let read = |body: &str| Response::new(200, body).json::<N>().map(|_| ());
    assert!(read(r#"{"n":1}"#).is_ok());
    for body in [r#"{"n":"1"}"#, "[]", "{}"] {
        assert!(matches!(read(body), Err(Error::Mistake(_))), "{body}");
    }
    for body in ["<html>", "", r#"{"n":"1"} x"#] {
        assert!(
            matches!(read(body), Err(Error::Problem(p)) if p.kind == Kind::Uncertain && p.wrong().is_none()),
            "{body}"
        );
    }
}

struct Everything;

impl SecretStore for Everything {
    fn check(&self, _: &Call) -> Result<()> {
        Ok(())
    }
    fn list(&self, _: &Call) -> Result<Vec<StoreKey>> {
        Ok(vec![])
    }
    fn fetch(&self, _: &Call, key: &str) -> Result<String> {
        Ok(key.into())
    }
}

impl Channel for Everything {
    fn send(&self, _: &Call, page: Page) -> Result<Sent> {
        Ok(Sent::new(page.id))
    }
}

impl Source for Everything {
    fn parse(&self, c: &Call, m: Message) -> Result<Vec<Signal>> {
        if m.body == b"keep" {
            c.remember(&json!({"n": 1}))?;
        }
        Ok(vec![])
    }
}

impl Tools for Everything {
    fn check(&self, _: &Call) -> Result<()> {
        Ok(())
    }
    fn tools(&self) -> &'static [Tool<Self>] {
        &[
            ("none", |_, _| Ok(Value::Null)),
            ("same", |_, c| c.arguments()),
        ]
    }
}

fn everything(c: &Call) -> Returned {
    match c.kind(&["secretStore", "channel", "source", "tools"])? {
        "secretStore" => secret_store(&Everything, c),
        "channel" => channel(&Everything, c),
        "source" => source(&Everything, c),
        "tools" => tools(&Everything, c),
        kind => crate::call::unknown(kind),
    }
}

#[test]
fn names() {
    for (mut head, want) in [
        (json!({}), None),
        (
            json!({"kinds":["tools","source","secretStore","channel"],"tools":["same","none"]}),
            None,
        ),
        (
            json!({"kinds":[]}),
            Some("the module provides channel, and this plugin's file has none"),
        ),
        (
            json!({"kinds":["tools","source"]}),
            Some("the module provides channel, and this plugin's file has source, tools"),
        ),
        (
            json!({"kinds":["tools","source","secretStore","channel","other"]}),
            Some(
                "the module doesn't provide other, and this plugin's file has channel, other, secretStore, source, tools",
            ),
        ),
        (
            json!({"tools":["same"]}),
            Some("tools has tool none, and this plugin's file has same"),
        ),
        (
            json!({"tools":["same","none","open"]}),
            Some("tools has no tool open, and this plugin's file has none, open, same"),
        ),
        (
            json!({"tools":["same","none","same"]}),
            Some("this plugin's file has the tool same twice"),
        ),
        (
            json!({"kinds":["tools","source","secretStore","channel","tools"]}),
            Some("this plugin's file has the kind tools twice"),
        ),
        (json!({"kind":"secretStore","tools":["open"]}), None),
    ] {
        if head["kind"].is_null() {
            head["kind"] = json!("tools");
        }
        head["fn"] = json!("check");
        let (said, _) = serve(head.to_string().as_bytes(), vec![], everything);
        assert_eq!(said.crash.as_deref(), want, "{head}");
    }
}

#[test]
fn duplicate_names_without_a_list_from_firstline() {
    struct Doors;
    impl Tools for Doors {
        fn check(&self, _: &Call) -> Result<()> {
            panic!("check ran")
        }
        fn tools(&self) -> &'static [Tool<Self>] {
            &[
                ("open", |_, _| Ok(Value::Null)),
                ("open", |_, _| Ok(Value::Null)),
            ]
        }
    }
    let head = br#"{"kind":"doors","fn":"check"}"#;
    let (said, _) = serve(head, vec![], |c| {
        c.kind(&["doors", "doors"])?;
        tools(&Doors, c)
    });
    assert_eq!(
        said.crash.as_deref(),
        Some("the kind doors is provided twice")
    );
    let (said, _) = serve(head, vec![], |c| tools(&Doors, c));
    assert_eq!(said.crash.as_deref(), Some("doors has the tool open twice"));
}

#[test]
fn families() {
    for (kind, function, input, body, want) in [
        ("secretStore", "check", json!(null), "", r#"{"op":"done"} "#),
        (
            "secretStore",
            "list",
            json!(null),
            "",
            r#"{"op":"done"} []"#,
        ),
        (
            "secretStore",
            "fetch",
            json!("12"),
            "",
            r#"{"op":"done"} "12""#,
        ),
        (
            "channel",
            "send",
            json!({"id": "7", "later": 1}),
            "",
            r#"{"op":"done"} {"ref":"7"}"#,
        ),
        (
            "source",
            "parse",
            json!({"headers": {}, "later": 7}),
            "x",
            r#"{"op":"done"} []"#,
        ),
        (
            "source",
            "parse",
            json!({}),
            "keep",
            r#"{"op":"done","crash":"a source can't remember anything"} "#,
        ),
        ("tools", "tools.none", json!({}), "", r#"{"op":"done"} "#),
        (
            "tools",
            "tools.same",
            json!({"a": [1.5]}),
            "",
            r#"{"op":"done"} {"a":[1.5]}"#,
        ),
        (
            "tools",
            "tools.other",
            json!({}),
            "",
            r#"{"op":"done","crash":"tools has no function tools.other"} "#,
        ),
        (
            "tools",
            "open",
            json!({}),
            "",
            r#"{"op":"done","crash":"tools has no function open"} "#,
        ),
        (
            "other",
            "check",
            json!({}),
            "",
            r#"{"op":"done","crash":"the module doesn't provide other"} "#,
        ),
    ] {
        assert_eq!(
            done(
                json!({"kind": kind, "fn": function, "settings": {}, "in": input, "later": 7}),
                body,
                everything
            ),
            want
        );
    }
}

/// Firstline has a table of all that a plugin is given and can answer. The crate says the same, key by key.
#[test]
fn the_api() {
    let internal = concat!(env!("CARGO_MANIFEST_DIR"), "/../../internal");
    if !std::path::Path::new(internal).exists() {
        return; // this is the crate alone, without Firstline
    }
    let api: Value = serde_json::from_slice(
        &std::fs::read(format!("{internal}/plugin/api/testdata/1/api.json")).unwrap(),
    )
    .unwrap();
    let object = |name: &str| -> BTreeMap<String, Value> {
        let o = api["objects"]
            .as_array()
            .unwrap()
            .iter()
            .find(|o| o["Name"] == name)
            .unwrap();
        o["Keys"]
            .as_array()
            .unwrap()
            .iter()
            .map(|k| (k["Name"].as_str().unwrap().into(), k.clone()))
            .collect()
    };
    let text = || "x".to_string();
    let texts = || [(text(), text())].into();
    let has = |name: &str, given: Value| {
        let got: BTreeMap<_, _> = given
            .as_object()
            .unwrap()
            .iter()
            .map(|(k, v)| (k.clone(), v.clone()))
            .collect();
        // One of every key, by the type that the table gives it.
        let want: BTreeMap<_, _> = object(name)
            .into_iter()
            .map(|(k, about)| {
                let v = match about["Type"].as_str().unwrap() {
                    "string" => json!("x"),
                    "boolean" => json!(true),
                    t if t.starts_with("Record<string, string") => json!({"x": "x"}),
                    t => panic!("{name} has a new type {t}"),
                };
                (k, v)
            })
            .collect();
        assert_eq!(got, want, "{name}");
        json!(want)
    };
    has("StoreKey", json!(StoreKey::new("x", Some(text()))));
    has("Sent", json!(Sent::new("x")));
    let signal = Signal {
        key: text(),
        state: text(),
        name: text(),
        summary: text(),
        url: text(),
        labels: texts(),
        changed_at: text(),
        impact: text(),
        heartbeat: true,
        payload: text(),
        secret_key: true,
    };
    has("Signal", json!(signal));
    let all = |name: &str| -> Value {
        object(name)
            .iter()
            .map(|(k, v)| {
                (
                    k.clone(),
                    if v["Type"] == "boolean" {
                        json!(true)
                    } else {
                        json!("x")
                    },
                )
            })
            .collect()
    };
    let page = Page {
        id: text(),
        title: text(),
        body: text(),
        text: text(),
        url: text(),
        ack_url: text(),
        urgent: true,
        r#final: true,
        asks: text(),
        severity: text(),
        status: text(),
        state: text(),
        since: text(),
    };
    assert_eq!(serde_json::from_value::<Page>(all("Page")).unwrap(), page);
    assert_eq!(
        object("Message").into_keys().collect::<Vec<_>>(),
        ["body", "headers"]
    );

    let kinds = |of: &str| -> Vec<String> {
        serde_json::from_value(object(of)["kind"]["Values"].clone()).unwrap()
    };
    let making = kinds("ProblemOptions");
    for kind in kinds("Problem") {
        let wire: crate::problem::Wire =
            serde_json::from_value(json!({"kind": kind, "field": "x", "code": 429, "text": "x"}))
                .unwrap();
        let Error::Problem(p) = wire.theirs() else {
            panic!("{kind}")
        };
        assert!(!matches!(p.kind, Kind::Unknown(_)), "{kind}");
        let Error::Problem(p) = problem(p.kind, "x") else {
            panic!("{kind}")
        };
        assert_eq!(p.wrong().is_none(), making.contains(&kind), "{kind}");
    }

    for f in api["families"].as_array().unwrap() {
        for function in f["Functions"].as_array().unwrap() {
            let input = if function["In"]["Type"] == "string" {
                json!("x")
            } else {
                json!({})
            };
            let got = done(
                json!({"kind": f["Name"], "fn": function["Name"], "settings": {}, "in": input}),
                "",
                everything,
            );
            assert!(got.starts_with(r#"{"op":"done"}"#), "{got}");
        }
    }
}
