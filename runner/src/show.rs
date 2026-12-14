//! The runner's own MCP server, `aviary`, which the harness of an agent that
//! draws surfaces gets. `aviary-runner mcp <socket> <skill>` serves it on
//! standard input and output. Its tool `show` draws surfaces in the
//! conversation, written in A2UI Express as the skill aviary-a2ui at
//! `<skill>` tells agents. The server passes each call to the runner over the
//! Unix socket and returns the runner's reply.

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

/// Serves the MCP server until the harness closes standard input.
pub async fn serve(socket: PathBuf, skill: PathBuf) -> Result<(), Box<dyn Error>> {
    let server = Server {
        socket,
        show: show(&skill),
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
        _: RequestContext<RoleServer>,
    ) -> Result<CallToolResponse, ErrorData> {
        if request.name != SHOW {
            return Err(ErrorData::invalid_params(
                format!("there is no tool {}", request.name),
                None,
            ));
        }
        let arguments = Value::Object(request.arguments.unwrap_or_default());
        Ok(match ask(&self.socket, &arguments).await {
            Reply::Text(text) => CallToolResult::success(vec![ContentBlock::text(text)]),
            Reply::Error(error) => CallToolResult::error(vec![ContentBlock::text(error)]),
        }
        .into())
    }
}

/// Passes a call to the runner and returns its reply.
async fn ask(socket: &Path, arguments: &Value) -> Reply {
    let asked = async {
        let stream = UnixStream::connect(socket).await?;
        let (read, mut write) = stream.into_split();
        write.write_all(format!("{arguments}\n").as_bytes()).await?;
        let mut line = String::new();
        BufReader::new(read).read_line(&mut line).await?;
        serde_json::from_str::<Reply>(&line).map_err(io::Error::other)
    };
    asked
        .await
        .unwrap_or_else(|error| Reply::Error(format!("The runner did not answer: {error}")))
}

/// Returns the tool `show`. Its description sends the agent to the skill at
/// `skill` for how to draw.
fn show(skill: &Path) -> Tool {
    let description = format!(
        "Shows a surface in the conversation: something that you draw for the person you work \
         with, such as a chart, a table, a few figures or a form. Draw one when it says more \
         than text would.

Write it in A2UI Express, in an <a2ui> block, as `ui`. Before you draw, read the skill {SKILL}, \
at {}: the rules of A2UI Express, the components and examples.",
        skill.display()
    );
    let input = json!({
        "type": "object",
        "properties": {
            "ui": {
                "type": "string",
                "description": "The surfaces to draw or change, in A2UI Express: an <a2ui> block.",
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
        let described = show(skill).description.unwrap_or_default();
        assert!(
            described.contains(
                "read the skill aviary-a2ui, at /home/.aviary/skills/aviary-a2ui/SKILL.md:"
            ),
            "{described}"
        );
    }
}
