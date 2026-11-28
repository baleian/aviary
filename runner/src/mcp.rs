//! The runner's own MCP server, which every harness gets. `aviary-runner mcp
//! <socket> [<skill>]` serves it on standard input and output. Its tool
//! `show` draws surfaces in the conversation, written in A2UI Express as the
//! skill aviary-a2ui at `<skill>` tells agents. The server passes each call
//! to the runner over the Unix socket and returns the runner's reply, which
//! for a call that waits on a surface comes once a person answers there.

use std::error::Error;
use std::io;
use std::path::{Path, PathBuf};
use std::sync::Arc;

use rmcp::model::{
    CallToolRequestParams, CallToolResponse, CallToolResult, ContentBlock, Implementation,
    ListToolsResult, PaginatedRequestParams, ServerCapabilities, ServerConfig, Tool,
    ToolAnnotations,
};
use rmcp::service::{RequestContext, RoleServer};
use rmcp::{ErrorData, ServerHandler, ServiceExt};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::net::UnixStream;

use crate::surfaces::SKILL;

/// The server's name. A harness names the server's tools after it.
pub const SERVER: &str = "aviary";
pub const SHOW: &str = "show";

/// The runner's reply to a call of `show`, as a line of JSON.
#[derive(Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Reply {
    /// The result of the call.
    Text(String),
    /// Why the call failed, for the agent.
    Error(String),
}

/// Serves the MCP server until the harness closes standard input. `skill` is
/// the path of the skill that teaches agents to draw, if the runner gave one.
pub async fn serve(socket: PathBuf, skill: Option<PathBuf>) -> Result<(), Box<dyn Error>> {
    let server = Server {
        socket,
        show: show(skill.as_deref()),
    };
    server
        .serve(rmcp::transport::stdio())
        .await?
        .waiting()
        .await?;
    Ok(())
}

struct Server {
    socket: PathBuf,
    show: Tool,
}

impl ServerHandler for Server {
    fn get_info(&self) -> ServerConfig {
        ServerConfig::new(ServerCapabilities::builder().enable_tools().build())
            .with_server_info(Implementation::new(SERVER, env!("CARGO_PKG_VERSION")))
    }

    async fn list_tools(
        &self,
        _: Option<PaginatedRequestParams>,
        _: RequestContext<RoleServer>,
    ) -> Result<ListToolsResult, ErrorData> {
        Ok(ListToolsResult::with_all_items(vec![self.show.clone()]))
    }

    async fn call_tool(
        &self,
        request: CallToolRequestParams,
        context: RequestContext<RoleServer>,
    ) -> Result<CallToolResponse, ErrorData> {
        if request.name != SHOW {
            return Err(ErrorData::invalid_params(
                format!("there is no tool {}", request.name),
                None,
            ));
        }
        let arguments = Value::Object(request.arguments.unwrap_or_default());
        // Dropping the connection of a call that the harness cancels ends the
        // runner's wait.
        let reply = tokio::select! {
            reply = ask(&self.socket, &arguments) => reply,
            () = context.ct.cancelled() => Reply::Error("The call was cancelled.".to_owned()),
        };
        Ok(match reply {
            Reply::Text(text) => CallToolResult::success(vec![ContentBlock::text(text)]),
            Reply::Error(error) => CallToolResult::error(vec![ContentBlock::text(error)]),
        }
        .into())
    }
}

/// Passes a call to the runner and returns its reply. The connection stays
/// open until the reply comes: the runner takes a closed connection for a
/// cancelled call.
async fn ask(socket: &Path, arguments: &Value) -> Reply {
    let asked = async {
        let stream = UnixStream::connect(socket).await?;
        let (read, mut write) = stream.into_split();
        write.write_all(format!("{arguments}\n").as_bytes()).await?;
        let mut line = String::new();
        BufReader::new(read).read_line(&mut line).await?;
        drop(write);
        serde_json::from_str::<Reply>(&line).map_err(io::Error::other)
    };
    asked
        .await
        .unwrap_or_else(|error| Reply::Error(format!("The runner did not answer: {error}")))
}

/// Returns the tool `show`. Its description sends the agent to the skill, at
/// `skill` if given, for how to draw.
fn show(skill: Option<&Path>) -> Tool {
    let read = match skill {
        Some(path) => format!("the skill {SKILL}, at {}", path.display()),
        None => format!("the skill {SKILL}"),
    };
    let description = format!(
        "Shows a surface in the conversation: something that you draw for the person you work \
         with, such as a chart, a table, a few figures or a form. Draw one when it says more \
         than text would.

Write it in A2UI Express, in an <a2ui> block, as `ui`. Before you draw, read {read}: the \
rules of A2UI Express, the components and examples.

`waits` names a surface on which a person answers before you go on, such as a form to fill in or \
a draft to agree on, and show then returns their answer. Without it, show returns at once."
    );
    let input = json!({
        "type": "object",
        "properties": {
            "ui": {
                "type": "string",
                "description": "The surfaces to draw or change, in A2UI Express: an <a2ui> block.",
            },
            "waits": {
                "type": "string",
                "description": "The ID of a surface on which a person answers before show returns.",
            },
        },
        "required": ["ui"],
    });
    let Value::Object(input) = input else {
        unreachable!()
    };
    Tool::new(SHOW, description, Arc::new(input))
        .with_annotations(ToolAnnotations::new().read_only(true).open_world(false))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn show_tells_where_the_skill_is() {
        let skill = Path::new("/home/.aviary/skills/aviary-a2ui/SKILL.md");
        let described = show(Some(skill)).description.unwrap_or_default();
        assert!(
            described.contains(
                "read the skill aviary-a2ui, at /home/.aviary/skills/aviary-a2ui/SKILL.md:"
            ),
            "{described}"
        );
        let described = show(None).description.unwrap_or_default();
        assert!(
            described.contains("read the skill aviary-a2ui:"),
            "{described}"
        );
    }
}
