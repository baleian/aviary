//! The MCP servers of a turn. The harness reaches a server over HTTP at its
//! URL, with the server's headers, and starts a server over stdio as a
//! command in the sandbox.

use std::collections::{BTreeMap, HashMap};

use agent_client_protocol::v1::schema::{
    EnvVariable, HttpHeader, McpCapabilities, McpServer, McpServerHttp, McpServerStdio,
};
use serde::Deserialize;
use serde_json::{Value, json};

use crate::show;

/// An MCP server of a turn.
#[derive(Deserialize, Clone, PartialEq)]
pub struct Server {
    /// Names the server in the events of the turn.
    pub id: String,
    /// Names the server, and its tools, to the harness.
    pub name: String,
    /// "http" for Streamable HTTP, or "stdio".
    pub transport: String,
    /// Where an "http" server is.
    #[serde(default)]
    url: String,
    /// Sent with every request to an "http" server.
    #[serde(default)]
    headers: Vec<Header>,
    /// The program of a "stdio" server, which the harness finds on its PATH
    /// unless this is a path.
    #[serde(default)]
    command: String,
    #[serde(default)]
    args: Vec<String>,
    /// Variables added to the environment of a "stdio" server.
    #[serde(default)]
    env: BTreeMap<String, String>,
}

/// A header of the requests to an MCP server.
#[derive(Deserialize, Clone, PartialEq)]
struct Header {
    name: String,
    value: String,
}

impl Server {
    /// Returns the server in its ACP form, or `None` if the harness does not
    /// support the server's transport. `takes` is what the harness says in
    /// its response to `initialize`; every harness takes servers over stdio.
    pub fn given(&self, takes: &McpCapabilities) -> Option<McpServer> {
        match self.transport.as_str() {
            "http" if takes.http => {
                let headers = self
                    .headers
                    .iter()
                    .map(|header| HttpHeader::new(&header.name, &header.value))
                    .collect();
                Some(McpServer::Http(
                    McpServerHttp::new(&self.name, &self.url).headers(headers),
                ))
            }
            "stdio" => {
                let env = self
                    .env
                    .iter()
                    .map(|(name, value)| EnvVariable::new(name, value))
                    .collect();
                Some(McpServer::Stdio(
                    McpServerStdio::new(&self.name, &self.command)
                        .args(self.args.clone())
                        .env(env),
                ))
            }
            _ => None,
        }
    }
}

/// Tells calls of MCP servers' tools from calls of the harness's own tools by
/// their titles. The image gives the title format in `AVIARY_MCP_TOOL_TITLE`,
/// with `{server}` and `{tool}` for the server's and the tool's names, such
/// as `{server}: {tool}`.
#[derive(Default)]
pub struct Titles {
    servers: Vec<Title>,
    /// The title of a call of show, for a harness that draws surfaces.
    show: Option<String>,
}

/// Updates may omit the title, even after completion. Keep only the ID
/// once a call ends. Unfinished calls need their fields in case they fail.
#[derive(Default)]
pub struct ShowCalls {
    calls: HashMap<String, ShowCall>,
    bytes: usize,
}

enum ShowCall {
    Pending(BTreeMap<String, Vec<u8>>),
    Completed,
    Failed,
}

impl ShowCalls {
    pub fn fits(&self, events: usize, bytes: u64) -> bool {
        self.calls.len() <= events && self.bytes as u64 <= bytes
    }

    pub fn report(
        &mut self,
        titles: &Titles,
        name: &'static str,
        mut call: Value,
    ) -> Option<(&'static str, Value)> {
        let id = call["id"].as_str()?;
        if !titles
            .show
            .as_ref()
            .is_some_and(|title| call["title"] == *title || self.calls.contains_key(id))
        {
            titles.mark(&mut call);
            return Some((name, call));
        }
        let state = self.calls.entry(id.to_owned()).or_insert_with(|| {
            self.bytes += id.len();
            ShowCall::Pending(BTreeMap::new())
        });
        let fields = match state {
            ShowCall::Completed => return None,
            ShowCall::Failed => return Some(("tool.update", call)),
            ShowCall::Pending(fields) => fields,
        };
        let failed = call["status"] == "failed";
        if !failed && call["status"] != "completed" {
            // Keep only the changed fields. A progress update need not
            // decode or copy a large input again.
            for (key, value) in std::mem::take(call.as_object_mut()?) {
                let bytes = serde_json::to_vec(&value).expect("encode show field");
                self.bytes += bytes.len();
                if let Some(old) = fields.insert(key, bytes) {
                    self.bytes -= old.len();
                }
            }
            return None;
        }
        for (key, bytes) in std::mem::take(fields) {
            self.bytes -= bytes.len();
            if failed && !call.as_object()?.contains_key(&key) {
                call[key] = serde_json::from_slice(&bytes).expect("stored show field");
            }
        }
        if failed {
            *state = ShowCall::Failed;
            call["mcp"] = json!({"server": show::SERVER, "slug": show::SERVER, "tool": show::SHOW});
            Some(("tool.call", call))
        } else {
            *state = ShowCall::Completed;
            None
        }
    }
}

/// The title of a call of a server's tool: the text before and after the
/// tool's name.
struct Title {
    id: String,
    name: String,
    before: String,
    after: String,
}

impl Titles {
    /// Returns the titles of the servers' tools, and of show if the harness
    /// draws surfaces.
    pub fn new(form: &str, servers: &[Server], surfaces: bool) -> Self {
        let Some((before, after)) = form.split_once("{tool}") else {
            return Self::default();
        };
        let titles = servers.iter().map(|server| Title {
            id: server.id.clone(),
            name: server.name.clone(),
            before: before.replace("{server}", &server.name),
            after: after.replace("{server}", &server.name),
        });
        let ours = |part: &str| part.replace("{server}", show::SERVER);
        Self {
            servers: titles.collect(),
            show: surfaces.then(|| format!("{}{}{}", ours(before), show::SHOW, ours(after))),
        }
    }

    /// Adds `mcp` to a tool call whose title is that of an MCP server's tool:
    /// the server's ID and name, and the tool's name.
    pub fn mark(&self, call: &mut Value) {
        let Some(title) = call.get("title").and_then(Value::as_str) else {
            return;
        };
        let found = self.servers.iter().find_map(|server| {
            let tool = title
                .strip_prefix(&server.before)?
                .strip_suffix(&server.after)?;
            (!tool.is_empty())
                .then(|| json!({"server": server.id, "slug": server.name, "tool": tool}))
        });
        if let Some(mcp) = found {
            call["mcp"] = mcp;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn servers(servers: Value) -> Vec<Server> {
        serde_json::from_value(servers).expect("parse servers")
    }

    #[test]
    fn show_releases_fields_and_routes_late_updates() {
        let titles = Titles::new("{server}: {tool}", &[], true);
        let mut shown = ShowCalls::default();
        for status in ["completed", "failed"] {
            let call = json!({"id":status,"title":"aviary: show","input":{"ui":"x".repeat(65536)}});
            assert!(shown.report(&titles, "tool.call", call).is_none());
            assert!(!shown.fits(10, 65536));
            let update = json!({"id":status,"status":status,"output":{"output":"y".repeat(65536)}});
            let event = shown.report(&titles, "tool.update", update);
            assert_eq!(event.is_some(), status == "failed");
            assert!(shown.fits(10, 32));
            let late = shown.report(&titles, "tool.update", json!({"id":status,"output":"late"}));
            assert_eq!(
                late.map(|(name, _)| name),
                (status == "failed").then_some("tool.update")
            );
        }
        assert_eq!(shown.bytes, "completedfailed".len());
    }

    #[test]
    fn servers_are_given_in_their_acp_form() {
        let servers = servers(json!([
            {"id": "1", "name": "tracker", "transport": "http", "url": "https://tracker.example.com/mcp",
                "headers": [{"name": "authorization", "value": "aviary"}]},
            {"id": "2", "name": "notes", "transport": "stdio", "command": "uvx",
                "args": ["notes-mcp", "--read-only"], "env": {"NOTES_DIR": "/home/notes", "LEVEL": "debug"}},
            {"id": "3", "name": "clock", "transport": "stdio", "command": "/usr/local/bin/clock"},
        ]));
        let takes: McpCapabilities = serde_json::from_value(json!({"http": true})).unwrap();
        let given: Vec<Value> = servers
            .iter()
            .map(|server| json!(server.given(&takes)))
            .collect();
        assert_eq!(
            given,
            [
                json!({
                    "type": "http", "name": "tracker", "url": "https://tracker.example.com/mcp",
                    "headers": [{"name": "authorization", "value": "aviary"}],
                }),
                json!({
                    "name": "notes", "command": "uvx", "args": ["notes-mcp", "--read-only"],
                    "env": [{"name": "LEVEL", "value": "debug"}, {"name": "NOTES_DIR", "value": "/home/notes"}],
                }),
                json!({"name": "clock", "command": "/usr/local/bin/clock", "args": [], "env": []}),
            ]
        );
    }

    #[test]
    fn servers_that_the_harness_does_not_take_are_not_given() {
        let servers = servers(json!([
            {"id": "1", "name": "tracker", "transport": "http", "url": "https://tracker.example.com/mcp"},
            {"id": "2", "name": "feed", "transport": "sse", "url": "https://feed.example.com/sse"},
            {"id": "3", "name": "later", "transport": "something-new", "address": "later:1"},
            {"id": "4", "name": "notes", "transport": "stdio", "command": "notes-mcp"},
        ]));
        // A harness that takes http and sse still gets no sse server.
        let all: McpCapabilities =
            serde_json::from_value(json!({"http": true, "sse": true})).unwrap();
        let given = |takes: &McpCapabilities| -> Vec<bool> {
            servers
                .iter()
                .map(|server| server.given(takes).is_some())
                .collect()
        };
        assert_eq!(given(&all), [true, false, false, true]);
        assert_eq!(
            given(&McpCapabilities::default()),
            [false, false, false, true]
        );
    }

    #[test]
    fn calls_of_mcp_tools_name_their_server_and_tool() {
        let servers = servers(json!([
            {"id": "1", "name": "tracker", "transport": "http", "url": "http://proxy/mcp"},
            {"id": "2", "name": "tracker-two", "transport": "stdio", "command": "tracker-mcp"},
        ]));
        // Returns the `mcp` that marks a call with the title.
        let marked = |form: &str, title: &str| {
            let mut call = json!({"id": "t1", "title": title});
            Titles::new(form, &servers, false).mark(&mut call);
            call.get("mcp").cloned()
        };
        let mcp = |server: &str, slug: &str, tool: &str| {
            Some(json!({"server": server, "slug": slug, "tool": tool}))
        };
        assert_eq!(
            marked("{server}: {tool}", "tracker: search_issues"),
            mcp("1", "tracker", "search_issues")
        );
        assert_eq!(
            marked("mcp.{server}.{tool}", "mcp.tracker-two.search"),
            mcp("2", "tracker-two", "search")
        );
        assert_eq!(
            marked("{server}_{tool}", "tracker_list_issues"),
            mcp("1", "tracker", "list_issues")
        );
        // A server whose name begins with another server's name.
        assert_eq!(
            marked("{server}_{tool}", "tracker-two_search"),
            mcp("2", "tracker-two", "search")
        );
        // Titles that name no tool of the turn's servers, and an image that
        // gives no format.
        for (form, title) in [
            ("{server}: {tool}", "cat notes.txt"),
            ("{server}: {tool}", "tracker: "),
            ("mcp.{server}.{tool}", "mcp.docs.search"),
            ("{server}", "tracker"),
            ("", "tracker: search"),
        ] {
            assert_eq!(marked(form, title), None, "form {form:?}, title {title:?}");
        }
        // A call without a title, as in most updates.
        let mut update = json!({"id": "t1", "status": "completed"});
        Titles::new("{server}: {tool}", &servers, false).mark(&mut update);
        assert_eq!(update, json!({"id": "t1", "status": "completed"}));
    }
}
