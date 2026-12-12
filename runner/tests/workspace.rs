//! Tests of the workspace API, with which a session's users browse and add
//! files.

mod support;

use std::fs::{self, File, Permissions};
use std::io::{Cursor, Read};
use std::os::unix::fs::{PermissionsExt, symlink};
use std::os::unix::net::UnixListener;
use std::path::Path;
use std::time::{Duration, UNIX_EPOCH};

use reqwest::StatusCode;
use serde_json::{Value, json};
use zip::{DateTime, ZipArchive};

use support::{Home, runner, start};

/// Creates a file at each path below `directory`, with the path as its
/// content, and any missing parent directories.
fn make(directory: &Path, paths: &[&str]) {
    for path in paths {
        let file = directory.join(path);
        fs::create_dir_all(file.parent().unwrap()).unwrap();
        fs::write(file, path).unwrap();
    }
}

/// Returns `field` of each entry in a listing.
fn fields<'a>(listing: &'a Value, field: &str) -> Vec<&'a str> {
    listing["entries"]
        .as_array()
        .unwrap()
        .iter()
        .map(|entry| entry[field].as_str().unwrap())
        .collect()
}

#[tokio::test(flavor = "multi_thread")]
async fn directory_lists_its_directories_first_and_each_kind_by_name() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    make(
        &workspace,
        &[
            "src/main.rs",
            "Docs/api.md",
            "b.txt",
            "A.txt",
            ".env",
            "a.txt",
        ],
    );
    let runner = start(runner(&home)).await;

    let (status, listing) = runner.asked("", &[]).await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(
        fields(&listing, "name"),
        ["Docs", "src", ".env", "A.txt", "a.txt", "b.txt"]
    );
    assert_eq!(listing["next"], Value::Null);
    let entries = listing["entries"].as_array().unwrap();
    // A directory has no size.
    assert_eq!(entries[1]["type"], "directory");
    assert_eq!(entries[1].get("size"), None);
    assert_eq!(entries[5]["type"], "file");
    assert_eq!(entries[5]["size"], 5);
    assert!(entries[5]["modified"].as_u64().unwrap() > 1_700_000_000_000);

    let (_, listing) = runner.asked("", &[("path", "src")]).await;
    assert_eq!(fields(&listing, "name"), ["main.rs"]);

    // A limited listing returns `next`, and the next listing continues from
    // there.
    let (_, first) = runner.asked("", &[("limit", "2")]).await;
    assert_eq!(fields(&first, "name"), ["Docs", "src"]);
    let after = first["next"].as_str().unwrap();
    let (_, second) = runner.asked("", &[("limit", "3"), ("after", after)]).await;
    assert_eq!(fields(&second, "name"), [".env", "A.txt", "a.txt"]);
    let after = second["next"].as_str().unwrap();
    // Even if its last entry is gone.
    fs::remove_file(workspace.join("a.txt")).unwrap();
    let (_, last) = runner.asked("", &[("limit", "3"), ("after", after)]).await;
    assert_eq!(fields(&last, "name"), ["b.txt"]);
    assert_eq!(last["next"], Value::Null);
}

#[tokio::test(flavor = "multi_thread")]
async fn link_is_listed_as_what_it_names_in_the_workspace() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    make(&workspace, &["reports/notes.md"]);
    make(home.path(), &["outside/secret"]);
    symlink("reports", workspace.join("latest")).unwrap();
    symlink("reports/notes.md", workspace.join("notes")).unwrap();
    symlink("../outside", workspace.join("out")).unwrap();
    symlink("nowhere", workspace.join("gone")).unwrap();
    let runner = start(runner(&home)).await;

    let (_, listing) = runner.asked("", &[]).await;
    assert_eq!(
        fields(&listing, "name"),
        ["latest", "reports", "gone", "notes", "out"]
    );
    assert_eq!(
        fields(&listing, "type"),
        ["directory", "directory", "symlink", "file", "symlink"]
    );
    let entries = listing["entries"].as_array().unwrap();
    assert_eq!(entries[0]["target"], "reports");
    assert_eq!(entries[1].get("target"), None);
    assert_eq!(entries[3]["size"], 16);
    assert_eq!(entries[4]["target"], "../outside");

    // A link is followed if its target is in the workspace.
    let (_, through) = runner.asked("", &[("path", "latest")]).await;
    assert_eq!(fields(&through, "name"), ["notes.md"]);
    let (status, _, read) = runner.content("notes", None).await;
    assert_eq!(
        (status, read),
        (StatusCode::OK, b"reports/notes.md".to_vec())
    );
    // And nowhere else.
    for path in ["out", "gone"] {
        let (status, refused) = runner.asked("", &[("path", path)]).await;
        assert_eq!(status, StatusCode::NOT_FOUND, "{path}");
        assert_eq!(refused, json!({"code": "not_found"}), "{path}");
    }
    let (status, _, _) = runner.content("out/secret", None).await;
    assert_eq!(status, StatusCode::NOT_FOUND);
}

#[tokio::test(flavor = "multi_thread")]
async fn listing_is_refused_outside_the_workspace_and_of_what_is_no_directory() {
    let home = Home::new();
    make(&home.path().join("workspace"), &["a.txt"]);
    let runner = start(runner(&home)).await;
    for (path, status, code) in [
        ("..", StatusCode::BAD_REQUEST, "invalid_path"),
        ("/etc", StatusCode::BAD_REQUEST, "invalid_path"),
        ("src/../..", StatusCode::BAD_REQUEST, "invalid_path"),
        ("missing", StatusCode::NOT_FOUND, "not_found"),
        ("a.txt", StatusCode::CONFLICT, "not_a_directory"),
    ] {
        let (answered, refused) = runner.asked("", &[("path", path)]).await;
        assert_eq!(answered, status, "{path}");
        assert_eq!(refused, json!({"code": code}), "{path}");
    }
    // `after` must be the `next` of a listing.
    let (answered, _) = runner.asked("", &[("after", "a.txt")]).await;
    assert_eq!(answered, StatusCode::BAD_REQUEST);
}

#[tokio::test(flavor = "multi_thread")]
async fn file_is_read_whole_or_a_range_of_it() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    let data: Vec<u8> = (0..25_600).map(|n| n as u8).collect();
    fs::write(workspace.join("data.bin"), &data).unwrap();
    make(&workspace, &["docs/보고서 (2).txt"]);
    let runner = start(runner(&home)).await;

    let (status, _, read) = runner.content("data.bin", None).await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(read, data);
    let (status, told, read) = runner.content("data.bin", Some("bytes=10-19")).await;
    assert_eq!(status, StatusCode::PARTIAL_CONTENT);
    assert_eq!(told, "bytes 10-19/25600");
    assert_eq!(read, &data[10..20]);
    let (status, told, read) = runner.content("data.bin", Some("bytes=25590-")).await;
    assert_eq!(status, StatusCode::PARTIAL_CONTENT);
    assert_eq!(told, "bytes 25590-25599/25600");
    assert_eq!(read, &data[25_590..]);
    let (status, _, _) = runner.content("data.bin", Some("bytes=25600-")).await;
    assert_eq!(status, StatusCode::RANGE_NOT_SATISFIABLE);

    let (status, _, read) = runner.content("docs/보고서 (2).txt", None).await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(read, "docs/보고서 (2).txt".as_bytes());

    // What is not a file is not opened.
    let _socket = UnixListener::bind(workspace.join("agent.sock")).unwrap();
    for (path, status, code) in [
        ("docs", StatusCode::CONFLICT, "is_a_directory"),
        ("", StatusCode::CONFLICT, "is_a_directory"),
        ("missing.txt", StatusCode::NOT_FOUND, "not_found"),
        ("data.bin/more", StatusCode::CONFLICT, "not_a_directory"),
        ("agent.sock", StatusCode::FORBIDDEN, "not_permitted"),
        (
            "../.aviary/harness-session",
            StatusCode::BAD_REQUEST,
            "invalid_path",
        ),
    ] {
        let (answered, _, refused) = runner.content(path, None).await;
        assert_eq!(answered, status, "{path}");
        let refused: Value = serde_json::from_slice(&refused).unwrap();
        assert_eq!(refused, json!({"code": code}), "{path}");
    }
}

#[tokio::test(flavor = "multi_thread")]
async fn file_that_the_runner_may_not_read_is_refused() {
    let home = Home::new();
    let file = home.path().join("workspace/secret.key");
    fs::write(&file, "secret").unwrap();
    fs::set_permissions(&file, Permissions::from_mode(0o000)).unwrap();
    // Root reads any file.
    if File::open(&file).is_ok() {
        return;
    }
    let runner = start(runner(&home)).await;

    let (status, _, refused) = runner.content("secret.key", None).await;
    assert_eq!(status, StatusCode::FORBIDDEN);
    let refused: Value = serde_json::from_slice(&refused).unwrap();
    assert_eq!(refused, json!({"code": "not_permitted"}));
}

#[tokio::test(flavor = "multi_thread")]
async fn file_is_written_with_the_directories_above_it() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    let runner = start(runner(&home)).await;

    let (status, written) = runner.store("reports/2026/summary.md", "one").await;
    assert_eq!(status, StatusCode::CREATED);
    assert_eq!(written["name"], "summary.md");
    assert_eq!(written["type"], "file");
    assert_eq!(written["size"], 3);
    let file = workspace.join("reports/2026/summary.md");
    assert_eq!(fs::read_to_string(&file).unwrap(), "one");
    // An existing file is replaced.
    let (status, written) = runner.store("reports/2026/summary.md", "two!").await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(written["size"], 4);
    assert_eq!(fs::read_to_string(&file).unwrap(), "two!");
    // The runner sets no size limit, and leaves no part file beside the file.
    let large = vec![b'a'; 5 << 20];
    let (status, written) = runner.store("reports/2026/large.bin", large.clone()).await;
    assert_eq!(status, StatusCode::CREATED);
    assert_eq!(written["size"], 5 << 20);
    assert_eq!(
        fs::read(workspace.join("reports/2026/large.bin")).unwrap(),
        large
    );
    let mut there: Vec<_> = fs::read_dir(workspace.join("reports/2026"))
        .unwrap()
        .map(|entry| entry.unwrap().file_name().into_string().unwrap())
        .collect();
    there.sort();
    assert_eq!(there, ["large.bin", "summary.md"]);

    for (path, status, code) in [
        ("reports", StatusCode::CONFLICT, "is_a_directory"),
        (
            "reports/2026/summary.md/x",
            StatusCode::CONFLICT,
            "not_a_directory",
        ),
        ("", StatusCode::BAD_REQUEST, "invalid_path"),
        ("../notes.txt", StatusCode::BAD_REQUEST, "invalid_path"),
        ("/etc/passwd", StatusCode::BAD_REQUEST, "invalid_path"),
    ] {
        let (answered, refused) = runner.store(path, "no").await;
        assert_eq!(answered, status, "{path}");
        assert_eq!(refused, json!({"code": code}), "{path}");
    }
    assert!(!home.path().join("notes.txt").exists());
}

#[tokio::test(flavor = "multi_thread")]
async fn file_is_not_written_through_a_link_that_leaves_the_workspace() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    make(&workspace, &["src/main.rs"]);
    make(home.path(), &["outside/secret"]);
    symlink("../outside", workspace.join("out")).unwrap();
    symlink("src", workspace.join("in")).unwrap();
    symlink("../outside/secret", workspace.join("named")).unwrap();
    let runner = start(runner(&home)).await;

    let (status, refused) = runner.store("out/x.txt", "no").await;
    assert_eq!(status, StatusCode::NOT_FOUND);
    assert_eq!(refused, json!({"code": "not_found"}));
    let (status, _) = runner.store("out/deeper/x.txt", "no").await;
    assert_eq!(status, StatusCode::NOT_FOUND);
    assert_eq!(
        fs::read_dir(home.path().join("outside")).unwrap().count(),
        1
    );
    // A link into the workspace is followed.
    let (status, _) = runner.store("in/y.txt", "yes").await;
    assert_eq!(status, StatusCode::CREATED);
    assert_eq!(
        fs::read_to_string(workspace.join("src/y.txt")).unwrap(),
        "yes"
    );
    // A file replaces a link, not the link's target.
    let (status, _) = runner.store("named", "mine").await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(fs::read_to_string(workspace.join("named")).unwrap(), "mine");
    assert!(!workspace.join("named").is_symlink());
    assert_eq!(
        fs::read_to_string(home.path().join("outside/secret")).unwrap(),
        "outside/secret"
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn search_finds_entries_by_their_names() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    make(
        &workspace,
        &[
            "src/checkout/total.ts",
            "src/subtotal.ts",
            "test/checkout/total.test.ts",
            "docs/Totals.md",
            "totally/keep",
            "README.md",
        ],
    );
    // Linked directories are not searched: this one would loop forever.
    symlink(".", workspace.join("src/again")).unwrap();
    let runner = start(runner(&home)).await;

    // Names that begin with the query come first, then the entries nearest
    // to the workspace.
    let (status, found) = runner.asked("/search", &[("query", "TOTAL")]).await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(
        fields(&found, "path"),
        [
            "totally",
            "docs/Totals.md",
            "src/checkout/total.ts",
            "test/checkout/total.test.ts",
            "src/subtotal.ts",
        ]
    );
    assert_eq!(found["truncated"], false);
    let entries = found["entries"].as_array().unwrap();
    assert_eq!(entries[0]["type"], "directory");
    assert_eq!(entries[1]["name"], "Totals.md");
    assert_eq!(entries[1]["size"], 14);

    let (_, some) = runner
        .asked("/search", &[("query", "total"), ("limit", "2")])
        .await;
    assert_eq!(fields(&some, "path"), ["totally", "docs/Totals.md"]);
    assert_eq!(some["truncated"], true);

    let (_, none) = runner.asked("/search", &[("query", "nothing")]).await;
    assert_eq!(none, json!({"entries": [], "truncated": false}));
    let (status, _) = runner.asked("/search", &[("query", "")]).await;
    assert_eq!(status, StatusCode::BAD_REQUEST);
}

#[tokio::test(flavor = "multi_thread")]
async fn directory_is_sent_as_a_zip_file() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    let reports = workspace.join("reports");
    make(
        &workspace,
        &[
            "reports/summary.md",
            "reports/보고서 (2).txt",
            "reports/run.sh",
            "README.md",
        ],
    );
    make(home.path(), &["outside/secret"]);
    fs::create_dir(reports.join("empty")).unwrap();
    fs::create_dir(reports.join("charts")).unwrap();
    // Larger than an archive chunk, and incompressible.
    let chart: Vec<u8> = (0..3_000_000u32)
        .map(|n| (n.wrapping_mul(2_654_435_761) >> 24) as u8)
        .collect();
    fs::write(reports.join("charts/a.png"), &chart).unwrap();
    fs::set_permissions(reports.join("run.sh"), Permissions::from_mode(0o755)).unwrap();
    symlink("summary.md", reports.join("latest")).unwrap();
    symlink("../../outside", reports.join("out")).unwrap();
    // 2026-01-02 03:04:06 UTC.
    let changed = UNIX_EPOCH + Duration::from_secs(1_767_323_046);
    File::options()
        .write(true)
        .open(reports.join("summary.md"))
        .unwrap()
        .set_modified(changed)
        .unwrap();
    let runner = start(runner(&home)).await;

    let (status, told, body) = runner.archive("reports").await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(told, "application/zip");
    let mut archive = ZipArchive::new(Cursor::new(body)).unwrap();
    let names: Vec<String> = archive
        .file_names()
        .map(|name| name.unwrap().into_owned())
        .collect();
    // The paths begin with the directory's name. Empty directories are
    // included, and links are stored as links.
    assert_eq!(
        names,
        [
            "reports/",
            "reports/charts/",
            "reports/charts/a.png",
            "reports/empty/",
            "reports/latest",
            "reports/out",
            "reports/run.sh",
            "reports/summary.md",
            "reports/보고서 (2).txt",
        ]
    );
    let mut read = |name: &str| {
        let mut file = archive.by_name(name).unwrap();
        let mut content = Vec::new();
        file.read_to_end(&mut content).unwrap();
        (
            content,
            file.unix_mode().unwrap(),
            file.is_symlink(),
            file.last_modified(),
        )
    };
    assert_eq!(read("reports/charts/a.png").0, chart);
    assert_eq!(
        read("reports/보고서 (2).txt").0,
        "reports/보고서 (2).txt".as_bytes()
    );
    let (content, mode, _, at) = read("reports/summary.md");
    assert_eq!(content, b"reports/summary.md");
    assert_eq!(mode & 0o111, 0);
    assert_eq!(
        at,
        Some(DateTime::from_date_and_time(2026, 1, 2, 3, 4, 6).unwrap())
    );
    assert_eq!(read("reports/run.sh").1 & 0o777, 0o755);
    // A link holds its target's path, not its content, wherever the target
    // is.
    let (names, _, link, _) = read("reports/latest");
    assert_eq!((names.as_slice(), link), (&b"summary.md"[..], true));
    assert_eq!(read("reports/out").0, b"../../outside");

    // The workspace itself is archived under its own name.
    let (status, _, body) = runner.archive("").await;
    assert_eq!(status, StatusCode::OK);
    let archive = ZipArchive::new(Cursor::new(body)).unwrap();
    let names: Vec<String> = archive
        .file_names()
        .map(|name| name.unwrap().into_owned())
        .collect();
    assert_eq!(&names[..2], ["workspace/", "workspace/README.md"]);
    assert_eq!(names.len(), 11);

    for (path, status, code) in [
        ("README.md", StatusCode::CONFLICT, "not_a_directory"),
        ("missing", StatusCode::NOT_FOUND, "not_found"),
        ("reports/out", StatusCode::NOT_FOUND, "not_found"),
        ("..", StatusCode::BAD_REQUEST, "invalid_path"),
    ] {
        let (answered, _, refused) = runner.archive(path).await;
        assert_eq!(answered, status, "{path}");
        let refused: Value = serde_json::from_slice(&refused).unwrap();
        assert_eq!(refused, json!({"code": code}), "{path}");
    }
}

#[tokio::test(flavor = "multi_thread")]
async fn file_is_written_only_as_the_request_requires_of_it() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    let runner = start(runner(&home)).await;

    // An entry and a read tell the version of a file, which changes with it.
    let (_, written) = runner.store("notes.md", "one").await;
    let version = written["version"].as_str().unwrap().to_owned();
    let (status, headers, _) = runner.read("notes.md", None).await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(headers["ETag"], format!("\"{version}\""));
    let (_, listing) = runner.asked("", &[]).await;
    assert_eq!(listing["entries"][0]["version"], version);

    // A write with the version replaces the file as it was read.
    let tag = format!("\"{version}\"");
    let (status, written) = runner
        .store_if("notes.md", "two!", &[("If-Match", &tag)])
        .await;
    assert_eq!(status, StatusCode::OK);
    assert_ne!(written["version"], version);
    // Not one that has changed since, or that is gone.
    let (status, refused) = runner
        .store_if("notes.md", "three", &[("If-Match", &tag)])
        .await;
    assert_eq!(status, StatusCode::PRECONDITION_FAILED);
    assert_eq!(refused, json!({"code": "changed"}));
    let (status, _) = runner
        .store_if("gone.md", "three", &[("If-Match", &tag)])
        .await;
    assert_eq!(status, StatusCode::PRECONDITION_FAILED);
    assert_eq!(
        fs::read_to_string(workspace.join("notes.md")).unwrap(),
        "two!"
    );
    assert!(!workspace.join("gone.md").exists());

    // A write of a new file leaves one that is there.
    let (status, refused) = runner
        .store_if("notes.md", "new", &[("If-None-Match", "*")])
        .await;
    assert_eq!(status, StatusCode::CONFLICT);
    assert_eq!(refused, json!({"code": "exists"}));
    let (status, _) = runner
        .store_if("new.md", "new", &[("If-None-Match", "*")])
        .await;
    assert_eq!(status, StatusCode::CREATED);
}

#[tokio::test(flavor = "multi_thread")]
async fn directory_is_made_with_the_directories_above_it() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    make(&workspace, &["notes.md"]);
    let runner = start(runner(&home)).await;

    let (status, made) = runner.make("reports/2026").await;
    assert_eq!(status, StatusCode::CREATED);
    assert_eq!(made["name"], "2026");
    assert_eq!(made["type"], "directory");
    assert!(workspace.join("reports/2026").is_dir());
    // One that is there stays as it is.
    let (status, made) = runner.make("reports").await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(made["name"], "reports");
    assert!(workspace.join("reports/2026").is_dir());

    for (path, status, code) in [
        ("notes.md", StatusCode::CONFLICT, "not_a_directory"),
        ("notes.md/x", StatusCode::CONFLICT, "not_a_directory"),
        ("", StatusCode::BAD_REQUEST, "invalid_path"),
        ("../reports", StatusCode::BAD_REQUEST, "invalid_path"),
    ] {
        let (answered, refused) = runner.make(path).await;
        assert_eq!(answered, status, "{path}");
        assert_eq!(refused, json!({"code": code}), "{path}");
    }
    assert!(!home.path().join("reports").exists());
}

#[tokio::test(flavor = "multi_thread")]
async fn file_or_directory_is_deleted_and_a_link_without_what_it_names() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    make(
        &workspace,
        &[
            "notes.md",
            "src/main.rs",
            "src/lib/util.rs",
            "kept/file.txt",
        ],
    );
    fs::write(home.path().join("outside.txt"), "outside").unwrap();
    symlink("kept", workspace.join("link")).unwrap();
    symlink("../outside.txt", workspace.join("out")).unwrap();
    let runner = start(runner(&home)).await;

    assert_eq!(runner.delete("notes.md").await.0, StatusCode::NO_CONTENT);
    assert!(!workspace.join("notes.md").exists());
    // A directory goes with all that it holds.
    assert_eq!(runner.delete("src").await.0, StatusCode::NO_CONTENT);
    assert!(!workspace.join("src").exists());
    // A link goes, and what it names stays, in the workspace or outside.
    assert_eq!(runner.delete("link").await.0, StatusCode::NO_CONTENT);
    assert_eq!(runner.delete("out").await.0, StatusCode::NO_CONTENT);
    assert!(workspace.join("kept/file.txt").is_file());
    assert!(home.path().join("outside.txt").is_file());

    for (path, status, code) in [
        ("notes.md", StatusCode::NOT_FOUND, "not_found"),
        ("nowhere/file.txt", StatusCode::NOT_FOUND, "not_found"),
        // The workspace itself stays.
        ("", StatusCode::BAD_REQUEST, "invalid_path"),
        ("../outside.txt", StatusCode::BAD_REQUEST, "invalid_path"),
    ] {
        let (answered, refused) = runner.delete(path).await;
        assert_eq!(answered, status, "{path}");
        assert_eq!(refused, json!({"code": code}), "{path}");
    }
    assert!(workspace.is_dir());
}

#[tokio::test(flavor = "multi_thread")]
async fn file_or_directory_is_moved_to_where_nothing_is() {
    let home = Home::new();
    let workspace = home.path().join("workspace");
    make(&workspace, &["notes.md", "src/main.rs", "taken.md"]);
    let runner = start(runner(&home)).await;

    // A file gets another name, and a directory moves under others, which
    // are made.
    let (status, moved) = runner.rename("notes.md", "README.md").await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(moved["name"], "README.md");
    assert_eq!(moved["type"], "file");
    assert_eq!(
        fs::read_to_string(workspace.join("README.md")).unwrap(),
        "notes.md"
    );
    assert!(!workspace.join("notes.md").exists());
    let (status, moved) = runner.rename("src", "old/2026/src").await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(moved["type"], "directory");
    assert!(workspace.join("old/2026/src/main.rs").is_file());

    for (from, to, status, code) in [
        ("README.md", "taken.md", StatusCode::CONFLICT, "exists"),
        ("README.md", "old", StatusCode::CONFLICT, "exists"),
        ("gone.md", "new.md", StatusCode::NOT_FOUND, "not_found"),
        (
            "README.md",
            "taken.md/x",
            StatusCode::CONFLICT,
            "not_a_directory",
        ),
        ("", "new", StatusCode::BAD_REQUEST, "invalid_path"),
        ("README.md", "", StatusCode::BAD_REQUEST, "invalid_path"),
        (
            "README.md",
            "../README.md",
            StatusCode::BAD_REQUEST,
            "invalid_path",
        ),
        // A directory does not move into itself.
        (
            "old",
            "old/2026/old",
            StatusCode::BAD_REQUEST,
            "invalid_path",
        ),
    ] {
        let (answered, refused) = runner.rename(from, to).await;
        assert_eq!(answered, status, "{from} to {to}");
        assert_eq!(refused, json!({"code": code}), "{from} to {to}");
    }
    assert_eq!(
        fs::read_to_string(workspace.join("taken.md")).unwrap(),
        "taken.md"
    );
}
