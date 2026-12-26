//! What is long goes ahead of the event that has it, as a body: in pieces that
//! the Supervisor saves and both sides let go of one by one. The event keeps
//! the beginning of a text, and names each body with its place.

use std::cmp::Reverse;
use std::collections::HashMap;
use std::io;

use serde::Serialize;
use serde_json::{Value, json};
use sha2::{Digest, Sha256};

use super::PLAN;

/// The event with a piece of a body.
pub(super) const BODY: &str = "body";

/// The most JSON of any event.
pub(super) const EVENT: usize = 2 << 20;

/// The most text of an event that others go on from, such as what the agent
/// says. Base64 can be split there too.
pub(super) const SAID: usize = 32 << 10;

/// The most JSON that an event has of a field, apart from the beginnings of
/// the texts that were taken out of it.
const INLINE: usize = 4 << 10;

/// The most of a text that an event has the beginning of.
const HEAD: usize = 1 << 10;

/// The most text of a piece of a body.
const PIECE: usize = 256 << 10;

/// The most texts that are taken out of a field, each as a body of its own.
const TEXTS: usize = 100;

/// The most JSON of a field that stays whole, such as an ID. The Supervisor
/// takes no more.
const WHOLE: usize = 64 << 10;

/// Where the pieces go: the log of the turn or that of the session.
pub(super) trait Ahead {
    /// The number of the event that comes next.
    fn next(&self) -> usize;

    /// Appends an event, unless there is no room for it.
    fn append(&mut self, name: &'static str, data: &Value) -> bool;
}

/// How an event names a body, as the Supervisor reads it.
#[derive(Serialize)]
pub(super) struct Ref {
    /// The JSON Pointer of the value in the event's data.
    at: String,
    body: String,
    end: usize,
    sha256: String,
    /// The body follows the text at the place, rather than being all of it.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    appends: bool,
    /// The body is the JSON of the value, in whose place is null.
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    json: bool,
}

/// The beginning of a body, or all of it, with its digest.
#[derive(Clone, Copy)]
struct Part {
    body: usize,
    end: usize,
    digest: [u8; 32],
}

/// The tools of a session with long values, by their IDs, and its plan if that
/// has any.
pub(super) type Items = HashMap<Option<String>, Item>;

/// The bodies that the values of an item name now. A harness tells all of a
/// value each time that it changes, and nothing goes twice.
#[derive(Default)]
pub(super) struct Item {
    /// By the field that has the value.
    parts: HashMap<String, Vec<Part>>,
    /// How long each of the bodies is. A value may have less of it.
    ends: HashMap<usize, usize>,
}

impl Item {
    /// Sends what the bodies do not have yet of the text. fresh are the parts
    /// that the same event names already.
    fn send(&mut self, text: &str, fresh: &[Part], log: &mut dyn Ahead) -> Option<Part> {
        let mut known: Vec<Part> = self
            .parts
            .values()
            .flatten()
            .chain(fresh)
            .copied()
            .collect();
        known.retain(|part| part.end <= text.len());
        known.sort_unstable_by_key(|part| part.end);
        let mut hash = Sha256::new();
        let mut hashed = 0;
        let mut begun = None;
        for part in known {
            hash.update(&text.as_bytes()[hashed..part.end]);
            hashed = part.end;
            if hash.clone().finalize()[..] != part.digest {
                continue;
            }
            if part.end == text.len() {
                return Some(part);
            }
            if self.ends[&part.body] == part.end {
                begun = Some(part);
            }
        }
        hash.update(&text.as_bytes()[hashed..]);
        let (body, start) = begun.map_or((log.next(), 0), |part| (part.body, part.end));
        if !send(body, start, &text[start..], log) {
            return None;
        }
        self.ends.insert(body, text.len());
        Some(Part {
            body,
            end: text.len(),
            digest: hash.finalize().into(),
        })
    }

    /// Takes the parts of the fields that an event has. The Supervisor lets go
    /// of a body once no field names it.
    fn set(&mut self, fields: HashMap<String, Vec<Part>>) {
        for (field, parts) in fields {
            if parts.is_empty() {
                self.parts.remove(&field);
            } else {
                self.parts.insert(field, parts);
            }
        }
        let parts = &self.parts;
        self.ends
            .retain(|body, _| parts.values().flatten().any(|part| part.body == *body));
    }
}

/// Appends the text to a body that has so many bytes.
fn send(body: usize, mut start: usize, text: &str, log: &mut dyn Ahead) -> bool {
    parts(text, PIECE).all(|text| {
        let piece = json!({"body": body.to_string(), "start": start, "text": text});
        start += text.len();
        log.append(BODY, &piece)
    })
}

/// Returns the data of as many events as it takes to say the text, of the
/// message if the harness tells.
pub(super) fn said(text: &str, message: Option<&Value>) -> impl Iterator<Item = Value> {
    parts(text, SAID).map(move |text| {
        let mut data = json!({"text": text});
        if let Some(message) = message {
            data["message_id"] = message.clone();
        }
        data
    })
}

/// Splits a text into parts of at most so many bytes, between characters.
pub(super) fn parts(mut text: &str, most: usize) -> impl Iterator<Item = &str> {
    std::iter::from_fn(move || {
        let (part, rest) = text.split_at(text.floor_char_boundary(most));
        text = rest;
        (!part.is_empty()).then_some(part)
    })
}

/// Takes what is long out of the fields of an event's data and sends it ahead.
/// Returns how the event names it, or `None` if there is no room for it, or
/// for what has to stay in the event.
pub(super) fn cut(
    name: &str,
    data: &mut Value,
    items: &mut Items,
    log: &mut dyn Ahead,
) -> Option<Vec<Ref>> {
    let of = match name {
        "tool.call" | "tool.update" => Some(data["id"].as_str().map(str::to_owned)),
        PLAN => Some(None),
        _ => None,
    };
    let mut item = of
        .as_ref()
        .and_then(|of| items.remove(of))
        .unwrap_or_default();
    let mut refs = Vec::new();
    let mut fresh = Vec::new();
    let mut fields = HashMap::new();
    for (field, value) in data.as_object_mut()? {
        let size = size(value);
        let mut parts = Vec::new();
        if size > INLINE {
            if stays(field) {
                if too_long(value) {
                    return None;
                }
                continue;
            }
            for taken in thin(&format!("/{}", escaped(field)), value, size) {
                let part = item.send(&taken.text, &fresh, log)?;
                refs.push(Ref {
                    at: taken.at,
                    body: part.body.to_string(),
                    end: part.end,
                    sha256: hex(&part.digest),
                    appends: taken.appends,
                    json: taken.json,
                });
                fresh.push(part);
                parts.push(part);
            }
        }
        fields.insert(field.clone(), parts);
    }
    if name == PLAN {
        // An event of a tool has what changed of it, and one of a plan all.
        item.parts.clear();
    }
    item.set(fields);
    if let Some(of) = of.filter(|_| !item.ends.is_empty()) {
        items.insert(of, item);
    }
    Some(refs)
}

/// Reports whether the value is more than an event has of a field that stays.
pub(super) fn too_long(value: &Value) -> bool {
    size(value) > WHOLE
}

/// Reports whether the field is one that the runner or the Supervisor acts on.
/// The names are those of the runner's events, and of ACP.
fn stays(field: &str) -> bool {
    matches!(
        field,
        "id" | "status"
            | "kind"
            | "started_at"
            | "ended_at"
            | "options"
            | "message_id"
            | "messageId"
            | "sessionId"
            | "terminalId"
            | "toolCallId"
            | "capabilities"
            | "exitStatus"
    )
}

/// A text that was taken out of a value, or the JSON of a part of the value.
struct Taken {
    at: String,
    text: String,
    appends: bool,
    json: bool,
}

/// Takes the longest texts out of the value, and if that is not enough its
/// largest members or all of it, until no more is left than an event has. What
/// is inside of another comes after it.
fn thin(at: &str, value: &mut Value, mut left: usize) -> Vec<Taken> {
    let mut long = Vec::new();
    find(value, &mut at.to_owned(), &mut long);
    long.sort_by_key(|(size, _)| Reverse(*size));
    let mut taken = Vec::new();
    let mut heads = 0;
    for (size, place) in long.into_iter().take(TEXTS) {
        if left <= INLINE {
            break;
        }
        let text = value.pointer_mut(&place[at.len()..]).expect("the text");
        let Value::String(whole) = text.take() else {
            unreachable!("found a text");
        };
        left -= size;
        let start = encoded(&whole);
        let shown = if start > 0 {
            // There can be many of these.
            left += start;
            &whole[..start]
        } else if heads < 2 && readable(&whole) {
            heads += 1;
            &whole[..whole.floor_char_boundary(HEAD)]
        } else {
            ""
        };
        *text = json!(shown);
        taken.push(Taken {
            at: place,
            text: whole[start..].to_owned(),
            appends: start > 0,
            json: false,
        });
    }
    if left > INLINE
        && let Value::Object(members) = value
    {
        let mut large: Vec<_> = members
            .iter()
            .filter(|(name, value)| !name.contains('\0') && (value.is_array() || value.is_object()))
            .map(|(name, value)| (size(value), name.clone()))
            .filter(|(size, _)| *size > HEAD)
            .collect();
        large.sort_by_key(|(size, _)| Reverse(*size));
        for (size, name) in large {
            if left <= INLINE {
                break;
            }
            left = left.saturating_sub(size);
            taken.push(Taken {
                at: format!("{at}/{}", escaped(&name)),
                text: members[&name].take().to_string(),
                appends: false,
                json: true,
            });
        }
    }
    if left > INLINE {
        taken.push(Taken {
            at: at.to_owned(),
            text: value.take().to_string(),
            appends: false,
            json: true,
        });
    }
    taken.reverse();
    taken
}

/// Finds the texts that are longer than their beginning, with the size of
/// their JSON and their place. An ID that a value has stays in it.
fn find(value: &Value, at: &mut String, found: &mut Vec<(usize, String)>) {
    let mut step = |name: &str, value: &Value, at: &mut String| {
        if matches!(value, Value::String(text) if text.len() <= HEAD)
            || !(value.is_string() || value.is_array() || value.is_object())
        {
            return;
        }
        let end = at.len();
        at.push('/');
        at.push_str(name);
        find(value, at, found);
        at.truncate(end);
    };
    match value {
        Value::Array(values) => {
            for (n, value) in values.iter().enumerate() {
                step(&n.to_string(), value, at);
            }
        }
        Value::Object(members) => {
            for (name, value) in members {
                if name != "id" && !name.contains('\0') {
                    step(&escaped(name), value, at);
                }
            }
        }
        Value::String(text) if text.len() > HEAD => found.push((size(value), at.clone())),
        _ => {}
    }
}

/// Returns the length of what comes before the base64 of a data URL, or 0.
fn encoded(text: &str) -> usize {
    const BASE64: &str = ";base64,";
    let head = &text[..text.floor_char_boundary(HEAD)];
    if !head.starts_with("data:") {
        return 0;
    }
    head.find(BASE64).map_or(0, |at| at + BASE64.len())
}

/// Reports whether the text begins with something else than base64, so that a
/// person can make use of the beginning.
fn readable(text: &str) -> bool {
    text.bytes()
        .take(HEAD)
        .any(|byte| !byte.is_ascii_alphanumeric() && !b"+/=-_\r\n".contains(&byte))
}

/// Returns the name as a step of a JSON Pointer.
fn escaped(name: &str) -> String {
    name.replace('~', "~0").replace('/', "~1")
}

/// Returns the size of the value's JSON.
fn size(value: &impl Serialize) -> usize {
    struct Count(usize);
    impl io::Write for Count {
        fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
            self.0 += bytes.len();
            Ok(bytes.len())
        }

        fn flush(&mut self) -> io::Result<()> {
            Ok(())
        }
    }
    let mut count = Count(0);
    serde_json::to_writer(&mut count, value).expect("encode a value");
    count.0
}

fn hex(digest: &[u8; 32]) -> String {
    digest.iter().map(|byte| format!("{byte:02x}")).collect()
}

/// A text that is sent as it comes, long before the event that names it.
pub(super) struct Growing {
    body: usize,
    end: usize,
    head: String,
    hash: Sha256,
}

impl Growing {
    pub fn new(log: &dyn Ahead) -> Self {
        Self {
            body: log.next(),
            end: 0,
            head: String::new(),
            hash: Sha256::new(),
        }
    }

    pub fn add(&mut self, text: &str, log: &mut dyn Ahead) -> bool {
        if self.end == 0 {
            self.head = text[..text.floor_char_boundary(HEAD)].to_owned();
        }
        let start = self.end;
        self.end += text.len();
        self.hash.update(text);
        send(self.body, start, text, log)
    }

    /// Returns the beginning of the text, and how an event names the rest at
    /// the place.
    pub fn name(self, at: &str) -> (String, Ref) {
        let named = Ref {
            at: at.to_owned(),
            body: self.body.to_string(),
            end: self.end,
            sha256: hex(&self.hash.finalize().into()),
            appends: false,
            json: false,
        };
        (self.head, named)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A log that keeps the bodies of an item as the Supervisor does: until no
    /// value names them any more.
    #[derive(Default)]
    struct Kept {
        events: usize,
        bodies: HashMap<String, String>,
        /// The bodies that the values of the item name, with their fields.
        named: Vec<(String, String)>,
        items: Items,
        room: Option<usize>,
    }

    impl Ahead for Kept {
        fn next(&self) -> usize {
            self.events + 1
        }

        fn append(&mut self, name: &'static str, data: &Value) -> bool {
            assert_eq!(name, BODY);
            assert!(data.to_string().len() <= EVENT);
            if self.room == Some(self.events) {
                return false;
            }
            self.events += 1;
            let text = data["text"].as_str().unwrap();
            assert!(!text.is_empty() && text.len() <= PIECE);
            let body = self
                .bodies
                .entry(data["body"].as_str().unwrap().to_owned())
                .or_default();
            assert_eq!(data["start"], body.len());
            body.push_str(text);
            true
        }
    }

    impl Kept {
        /// Cuts the data, and checks that the event has little of it and that
        /// all of it can be read. Returns the event and what it names.
        fn cut(&mut self, name: &str, data: &Value) -> (Value, Value) {
            let mut event = data.clone();
            let mut items = std::mem::take(&mut self.items);
            let refs = cut(name, &mut event, &mut items, self).expect("room");
            // The Supervisor takes no more of a field.
            assert!(event.as_object().unwrap().values().all(|v| !too_long(v)));
            self.items = items;
            self.events += 1;
            let refs = json!(refs);
            self.named
                .retain(|(field, _)| name != PLAN && data.get(field).is_none());
            for named in refs.as_array().unwrap() {
                let field = named["at"].as_str().unwrap().split('/').nth(1).unwrap();
                let body = named["body"].as_str().unwrap();
                self.named.push((field.to_owned(), body.to_owned()));
            }
            self.bodies
                .retain(|id, _| self.named.iter().any(|(_, body)| body == id));
            assert_eq!(self.taken(), self.bodies.len());
            assert_eq!(&self.whole(&event, &refs), data);
            (event, refs)
        }

        /// How many bodies the runner takes the Supervisor to have.
        fn taken(&self) -> usize {
            self.items.values().map(|item| item.ends.len()).sum()
        }

        fn whole(&self, event: &Value, refs: &Value) -> Value {
            let mut whole = event.clone();
            for named in refs.as_array().unwrap() {
                let end = named["end"].as_u64().unwrap() as usize;
                let body = &self.bodies[named["body"].as_str().unwrap()][..end];
                assert_eq!(named["sha256"], hex(&Sha256::digest(body).into()));
                let value = whole.pointer_mut(named["at"].as_str().unwrap()).unwrap();
                *value = if named["json"] == true {
                    assert!(value.is_null());
                    serde_json::from_str(body).unwrap()
                } else if named["appends"] == true {
                    json!(value.as_str().unwrap().to_owned() + body)
                } else {
                    assert!(body.starts_with(value.as_str().unwrap()));
                    json!(body)
                };
            }
            whole
        }
    }

    fn at(refs: &Value) -> Vec<&str> {
        let refs = refs.as_array().unwrap();
        refs.iter().map(|r| r["at"].as_str().unwrap()).collect()
    }

    #[test]
    fn a_short_event_stays_as_it_is() {
        let mut log = Kept::default();
        let data = json!({"id": "t", "output": "x".repeat(4094), "content": [{"text": "가".repeat(1000)}]});
        let (event, refs) = log.cut("tool.call", &data);
        assert_eq!((event, refs, log.events), (data, json!([]), 1));
    }

    #[test]
    fn a_long_text_leaves_its_beginning() {
        let mut log = Kept::default();
        let text = format!("log of 🌙\0\n{}", "가".repeat(200_000));
        let picture = "iVBORw0K".repeat(100_000);
        let data = json!({
            "id": "t", "title": "a".repeat(2000), "output": {"a/b~": [1, text]},
            "content": [{"type": "text", "text": text}, {"type": "image", "data": picture, "mimeType": "image/png"}],
            "meta": {"url": format!("data:image/png;base64,{picture}")},
        });
        let (event, refs) = log.cut("tool.call", &data);
        assert!(event.to_string().len() < 8192);
        assert_eq!(event["title"], data["title"]);
        assert_eq!(
            event["content"][0]["text"].as_str().unwrap().len(),
            text.floor_char_boundary(HEAD)
        );
        assert_eq!(event["content"][1]["data"], "");
        assert_eq!(event["meta"]["url"], "data:image/png;base64,");
        let mut places = at(&refs);
        places.sort_unstable();
        assert_eq!(
            places,
            [
                "/content/0/text",
                "/content/1/data",
                "/meta/url",
                "/output/a~1b~0/1"
            ]
        );
        // The same text goes once, wherever it is.
        assert_eq!(log.bodies.len(), 2);
    }

    #[test]
    fn many_short_values_are_a_body_together() {
        let mut log = Kept::default();
        let rows: Vec<_> = (0..50_000).map(|n| json!({"n": n, "ok": true})).collect();
        let data = json!({
            "id": "9", "output": rows,
            "tool_call": {"id": "t", "title": "Write", "input": {"rows": rows, "note": "x y".repeat(1000)}},
            "input": {"\0": "a".repeat(5000)}, "options": [{"id": "once"}],
        });
        let (event, refs) = log.cut("tool.call", &data);
        assert_eq!(
            event,
            json!({
                "id": "9", "output": null, "tool_call": {"id": "t", "title": "Write", "input": null},
                "input": null, "options": [{"id": "once"}],
            })
        );
        let places = at(&refs);
        assert_eq!(places.len(), 4);
        // Whoever puts them back begins with the outer one.
        assert!(
            places.iter().position(|at| *at == "/tool_call/input")
                < places.iter().position(|at| *at == "/tool_call/input/note")
        );
        // What stays of each address counts.
        let address = format!("data:image/png;name={};base64,", "a".repeat(900));
        let pictures: Vec<_> = (0..90).map(|n| format!("{address}{n:0200}")).collect();
        let data = json!({"id": "t", "output": pictures});
        let (event, _) = Kept::default().cut("tool.call", &data);
        assert_eq!(event["output"], Value::Null);
        // Only so many texts are taken out one by one.
        let texts: Vec<_> = (0..1000).map(|n| format!("{n} ").repeat(500)).collect();
        let data = json!({"id": "t", "output": texts});
        let (event, refs) = Kept::default().cut("tool.call", &data);
        assert_eq!(event["output"], Value::Null);
        assert_eq!((at(&refs)[0], at(&refs).len()), ("/output", TEXTS + 1));
    }

    #[test]
    fn what_was_sent_does_not_go_again() {
        let mut log = Kept::default();
        let mut said = String::from("log\n");
        let mut sent = 0;
        for n in 0..50 {
            said.push_str(&format!("line {n} 가\n").repeat(500));
            let data = json!({"id": "t", "status": "in_progress", "output": said, "content": [{"text": said}]});
            let (_, refs) = log.cut("tool.update", &data);
            let (_, again) = log.cut("tool.update", &data);
            assert_eq!(refs, again);
            assert_eq!((refs[0]["body"].clone(), at(&refs).len()), (json!("1"), 2));
            sent += 1;
            assert_eq!(
                log.events,
                sent + 2 * (n + 1),
                "each part once, and two events"
            );
        }
        assert_eq!(log.bodies.len(), 1);

        // One field goes on, and the other keeps what it has.
        let short = said.clone();
        said.push_str("the end");
        let (_, refs) = log.cut("tool.update", &json!({"id": "t", "output": said}));
        assert_eq!(
            (refs[0]["body"].clone(), log.bodies["1"].len()),
            (json!("1"), said.len())
        );
        // What another field has is there for this one, but nothing can follow it.
        let other = format!("{short}something else");
        let (_, refs) = log.cut("tool.update", &json!({"id": "t", "output": short}));
        assert_eq!(
            (refs[0]["body"].clone(), refs[0]["end"].clone()),
            (json!("1"), json!(short.len()))
        );
        let (_, refs) = log.cut("tool.update", &json!({"id": "t", "output": other}));
        assert_ne!(refs[0]["body"], "1");

        // Nothing names the first body any more, so the Supervisor lets go of it.
        log.cut("tool.update", &json!({"id": "t", "content": []}));
        let (_, refs) = log.cut(
            "tool.update",
            &json!({"id": "t", "content": [{"text": short}]}),
        );
        assert_ne!(refs[0]["body"], "1");
        assert_eq!(log.bodies.len(), 2);
        log.cut(
            "tool.update",
            &json!({"id": "t", "content": [], "output": null}),
        );
        assert!(log.items.is_empty());
    }

    /// Whatever changes of a tool or a plan, and in whatever order, each value
    /// is whole with the bodies that are still there.
    #[test]
    fn every_change_names_bodies_that_are_there() {
        let mut seed = 1_u64;
        let mut pick = |most: usize| {
            seed ^= seed << 13;
            seed ^= seed >> 7;
            seed ^= seed << 17;
            (seed % most as u64) as usize
        };
        let log_of = |lines: usize| "a line of a log\n".repeat(lines);
        let picture = "iVBORw0K".repeat(600);
        let rows: Vec<_> = (0..600).map(|n| json!([n, null])).collect();
        let values = [
            json!(null),
            json!("short"),
            json!(log_of(300)),
            json!(log_of(400)),
            json!([{"text": log_of(300)}, {"data": picture}]),
            json!([{"text": log_of(500)}, {"uri": format!("data:image/png;base64,{picture}")}]),
            json!({"rows": rows, "note": log_of(400)}),
            json!(rows),
        ];
        for name in ["tool.update", PLAN] {
            for _ in 0..50 {
                let mut log = Kept::default();
                for _ in 0..12 {
                    let mut data = json!({"id": "t"});
                    for field in ["input", "output", "content", "meta"] {
                        if pick(2) == 0 {
                            data[field] = values[pick(values.len())].clone();
                        }
                    }
                    log.cut(name, &data);
                }
            }
        }
    }

    #[test]
    fn an_event_without_room_is_not_sent() {
        let data = json!({"id": "t", "output": "log ".repeat(200_000)});
        for room in 0..4 {
            let mut log = Kept {
                room: Some(room),
                ..Kept::default()
            };
            assert!(cut("tool.call", &mut data.clone(), &mut Items::new(), &mut log).is_none());
        }
        // Nor is one whose ID nobody could use without all of it.
        for field in ["id", "options", "terminalId"] {
            let (mut log, mut data) = (Kept::default(), json!({field: "x".repeat(WHOLE)}));
            assert!(cut("tool.call", &mut data, &mut Items::new(), &mut log).is_none());
        }
    }

    #[test]
    fn a_growing_text_is_named_at_its_end() {
        let mut log = Kept {
            events: 4,
            ..Kept::default()
        };
        let mut growing = Growing::new(&log);
        let text = "가나다 ".repeat(100_000);
        for part in parts(&text, 300_000) {
            assert!(growing.add(part, &mut log));
        }
        let (head, named) = growing.name("/content/0/text");
        let event = json!({"content": [{"text": head}]});
        assert_eq!(
            log.whole(&event, &json!([named])),
            json!({"content": [{"text": text}]})
        );
        assert!(log.bodies.contains_key("5"));
    }

    #[test]
    fn parts_are_split_between_characters() {
        assert_eq!(parts("", 4).count(), 0);
        assert_eq!(
            parts("가나🌙a", 4).collect::<Vec<_>>(),
            ["가", "나", "🌙", "a"]
        );
        assert_eq!(parts("YWJjZGVm", 4).collect::<Vec<_>>(), ["YWJj", "ZGVm"]);
    }
}
