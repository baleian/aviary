//! The files that the session's messages name, which the Supervisor writes
//! into the home before their message's turn:
//!
//!   PUT /files/{path}   writes a file, and answers with its `file` URI
//!
//! They are under `.attachments` in the home, where the agent reads them, and
//! stay there for later turns.

use std::env;
use std::fs::{self, File};
use std::io::{self, BufWriter, Read, Write};
use std::path::{Component, Path, PathBuf};
use std::process;

use axum::Json;
use axum::extract::{Path as Named, Request};
use axum::http::StatusCode;
use axum::response::{IntoResponse, Response};
use futures::TryStreamExt;
use serde_json::json;
use tokio::task;
use tokio_util::io::{StreamReader, SyncIoBridge};

/// The directory of the files, relative to the home.
pub(crate) const DIRECTORY: &str = ".attachments";

/// Returns the directory of the files, or `None` if HOME is not set.
fn directory() -> Option<PathBuf> {
    Some(PathBuf::from(env::var_os("HOME")?).join(DIRECTORY))
}

/// Writes the request body to the file at `path`, relative to the directory
/// of the files, and answers with the file's URI. An existing file is
/// replaced, so the request can be retried. A full volume is reported as 507
/// Insufficient Storage.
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
    let uri = address(&to);
    let body = request.into_body().into_data_stream();
    let file = SyncIoBridge::new(Box::pin(StreamReader::new(body.map_err(io::Error::other))));
    match task::spawn_blocking(move || write(file, &to)).await {
        Ok(Ok(())) => Json(json!({"uri": uri})).into_response(),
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
fn below(path: &str) -> Option<&Path> {
    let path = Path::new(path);
    let stays = path
        .components()
        .all(|part| matches!(part, Component::Normal(_)));
    (stays && path.file_name().is_some()).then_some(path)
}

/// Writes what is read from `file` to the file at `to`. The file appears
/// under its name only when it is complete, so the agent never reads a part
/// of it.
pub(crate) fn write(mut file: impl Read, to: &Path) -> io::Result<()> {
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
    fn a_file_is_written_whole_under_its_name() {
        let home = TempDir::new().unwrap();
        let to = home.path().join("3/notes.txt");
        write(&b"first"[..], &to).unwrap();
        write(&b"second"[..], &to).unwrap();
        assert_eq!(fs::read_to_string(&to).unwrap(), "second");
        let left: Vec<_> = fs::read_dir(home.path().join("3"))
            .unwrap()
            .map(|entry| entry.unwrap().file_name())
            .collect();
        assert_eq!(left, ["notes.txt"], "only the file is left");
    }

    #[test]
    fn uri_escapes_only_what_ends_a_path() {
        for (path, uri) in [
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
        ] {
            assert_eq!(address(Path::new(path)), uri, "{path}");
        }
    }
}
