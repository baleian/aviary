//! The files attached to the session's messages, which are written into the
//! home before their message's turn:
//!
//!   PUT /files/{path}   writes a file
//!
//! They are under `.attachments` in the home, where the agent reads them, and
//! stay there for later turns. A turn's prompt links the files of its message,
//! and the files elsewhere that the message names.

use std::env;
use std::fs::{self, File};
use std::io::{self, BufWriter, Read, Write};
use std::path::{Component, Path, PathBuf};
use std::process;

use agent_client_protocol::v1::schema::{ContentBlock, ResourceLink, TextContent};
use axum::extract::{Path as Named, Request};
use axum::http::StatusCode;
use axum::response::{IntoResponse, Response};
use futures::TryStreamExt;
use serde::Deserialize;
use tokio::task;
use tokio_util::io::{StreamReader, SyncIoBridge};

/// The attachments directory, relative to the home.
const DIRECTORY: &str = ".attachments";

/// Returns the attachments directory, or `None` if HOME is not set.
fn directory() -> Option<PathBuf> {
    Some(PathBuf::from(env::var_os("HOME")?).join(DIRECTORY))
}

/// Writes the request body to the file at `path`, relative to the attachments
/// directory. An existing file is replaced, so the request can be retried. A
/// full volume is reported as 507 Insufficient Storage.
pub async fn receive(Named(path): Named<String>, request: Request) -> Response {
    let Some(path) = below(&path) else {
        return refuse(
            StatusCode::BAD_REQUEST,
            "the path names no file below the directory of the files",
        );
    };
    let Some(directory) = directory() else {
        return refuse(StatusCode::INTERNAL_SERVER_ERROR, "HOME is not set");
    };
    let to = directory.join(path);
    let body = request.into_body().into_data_stream();
    let file = SyncIoBridge::new(Box::pin(StreamReader::new(body.map_err(io::Error::other))));
    match task::spawn_blocking(move || write(file, &to)).await {
        Ok(Ok(())) => StatusCode::NO_CONTENT.into_response(),
        Ok(Err(error)) => {
            eprintln!("write a file: {error}");
            let full = matches!(
                error.kind(),
                io::ErrorKind::StorageFull | io::ErrorKind::QuotaExceeded
            );
            let status = if full {
                StatusCode::INSUFFICIENT_STORAGE
            } else {
                StatusCode::INTERNAL_SERVER_ERROR
            };
            refuse(status, error)
        }
        Err(panicked) => refuse(StatusCode::INTERNAL_SERVER_ERROR, panicked),
    }
}

fn refuse(status: StatusCode, why: impl ToString) -> Response {
    (status, why.to_string() + "\n").into_response()
}

/// A file elsewhere that a message names: its address, and its name if the
/// message gives one.
#[derive(Deserialize)]
pub struct Link {
    url: String,
    #[serde(default)]
    name: String,
}

/// Returns a message's prompt: its text, followed by a link to each of its
/// files in order, and then to each of the files elsewhere that it names. A
/// message of files alone has no text block. `files` are relative to the
/// attachments directory.
///
/// A link gives only the file's name and URI, not its type: a harness that is
/// told the type may pass the file to its model as that kind of content, and
/// a model that does not take it refuses this prompt and every later one.
pub fn prompt(text: String, files: &[String], links: &[Link]) -> io::Result<Vec<ContentBlock>> {
    let mut blocks = Vec::with_capacity(files.len() + links.len() + 1);
    if (files.is_empty() && links.is_empty()) || !text.is_empty() {
        blocks.push(ContentBlock::Text(TextContent::new(text)));
    }
    if !files.is_empty() {
        let directory = directory().ok_or_else(|| io::Error::other("HOME is not set"))?;
        for file in files {
            let path = directory.join(file);
            let name = path.file_name().unwrap_or_default().to_string_lossy();
            blocks.push(ContentBlock::ResourceLink(ResourceLink::new(
                name,
                address(&path),
            )));
        }
    }
    for link in links {
        // A file without a name is named by the end of its address.
        let name = match link.name.as_str() {
            "" => {
                let path = link.url.split(['?', '#']).next().unwrap_or_default();
                path.trim_end_matches('/')
                    .rsplit('/')
                    .next()
                    .unwrap_or_default()
            }
            name => name,
        };
        blocks.push(ContentBlock::ResourceLink(ResourceLink::new(
            name,
            link.url.as_str(),
        )));
    }
    Ok(blocks)
}

/// Returns the path as a `file` URI. Only characters that would end the path
/// or begin an escape are escaped: a harness may show the URI to its model as
/// it is, and the model then reads the path from it.
fn address(path: &Path) -> String {
    let mut address = String::from("file://");
    for character in path.to_string_lossy().chars() {
        match character {
            '%' => address.push_str("%25"),
            '#' => address.push_str("%23"),
            '?' => address.push_str("%3F"),
            other => address.push(other),
        }
    }
    address
}

/// Returns the path if it stays below the directory that it is relative to,
/// and names a file there.
pub fn below(path: &str) -> Option<&Path> {
    let path = Path::new(path);
    let stays = path
        .components()
        .all(|part| matches!(part, Component::Normal(_)));
    (stays && path.file_name().is_some()).then_some(path)
}

/// Writes what is read from `file` to the file at `to`. The file appears
/// under its name only when it is complete, so the agent never reads a part
/// of it.
pub fn write(mut file: impl Read, to: &Path) -> io::Result<()> {
    let (Some(directory), Some(name)) = (to.parent(), to.file_name()) else {
        return Err(io::Error::other("the path names no file"));
    };
    fs::create_dir_all(directory)?;
    let part = directory.join(format!(
        ".{}.{}.part",
        name.to_string_lossy(),
        process::id()
    ));
    let written = File::create(&part).and_then(|created| {
        let mut into = BufWriter::new(created);
        io::copy(&mut file, &mut into)?;
        into.flush()
    });
    let named = written.and_then(|()| fs::rename(&part, to));
    if named.is_err() {
        // The write's error says more than this one.
        let _ = fs::remove_file(&part);
    }
    named
}

#[cfg(test)]
mod tests {
    use tempfile::TempDir;

    use super::*;

    #[test]
    fn path_stays_below_the_directory() {
        for path in ["notes.txt", "3/notes.txt", "3/보고서 2026.pdf", "a/b/c"] {
            assert_eq!(below(path), Some(Path::new(path)), "{path}");
        }
        for path in [
            "",
            "/",
            "..",
            "../notes.txt",
            "3/../../notes.txt",
            "/etc/passwd",
        ] {
            assert_eq!(below(path), None, "{path}");
        }
    }

    #[test]
    fn address_escapes_only_what_would_end_or_escape_the_path() {
        for (path, address) in [
            (
                "/home/.attachments/3/notes.txt",
                "file:///home/.attachments/3/notes.txt",
            ),
            (
                "/home/.attachments/3/보고서 (2).pdf",
                "file:///home/.attachments/3/보고서 (2).pdf",
            ),
            (
                "/home/.attachments/3/100% #1?.txt",
                "file:///home/.attachments/3/100%25 %231%3F.txt",
            ),
            (
                "/home/.attachments/3/%41&b=[c].txt",
                "file:///home/.attachments/3/%2541&b=[c].txt",
            ),
        ] {
            assert_eq!(super::address(Path::new(path)), address, "{path}");
        }
    }

    #[test]
    fn file_is_written_whole_and_replaces_the_one_that_is_there() {
        let directory = TempDir::new().unwrap();
        let to = directory.path().join("3/notes.txt");
        write(&b"first"[..], &to).unwrap();
        assert_eq!(fs::read(&to).unwrap(), b"first");
        write(&b"second, and longer"[..], &to).unwrap();
        assert_eq!(fs::read(&to).unwrap(), b"second, and longer");

        // A file that does not arrive whole leaves the existing one, and no
        // part file beside it.
        struct Cut;
        impl Read for Cut {
            fn read(&mut self, _: &mut [u8]) -> io::Result<usize> {
                Err(io::Error::other("the sender is gone"))
            }
        }
        assert!(write(Cut, &to).is_err());
        assert_eq!(fs::read(&to).unwrap(), b"second, and longer");
        let beside: Vec<_> = fs::read_dir(to.parent().unwrap())
            .unwrap()
            .map(|entry| entry.unwrap().file_name())
            .collect();
        assert_eq!(beside, ["notes.txt"]);
    }
}
