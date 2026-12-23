// The workspaces of the example installation's sessions, as the API serves
// them: the directory of a session's sandbox where its agent works, which
// is a repository here, with a directory of many files, a file too large
// to show, a picture and a link.
import type { Entry } from "../client/api.ts";
import { actsIn } from "../shell/roles.ts";
import { me } from "./installation.ts";
import { forbidden, type Handler, notFound, refused } from "./answer.ts";
import { changed } from "./events.ts";
import { sessions, turns } from "./sessions.ts";

// What a workspace has at a path: a file with its bytes, or with only how
// large it is, a directory, or a link with the path that it names.
type Node =
  | { type: "file"; bytes?: Blob; size: number; modified: number }
  | { type: "directory"; modified: number }
  | { type: "symlink"; target: string; modified: number };

const day = 24 * 60 * 60 * 1000;
const began = Date.now() - 3 * day;

// A picture: the latency before and after a cache, as a chart.
const chart = [
  '<svg xmlns="http://www.w3.org/2000/svg" width="640" height="320" viewBox="0 0 320 160">',
  '<rect width="320" height="160" fill="#fff"/>',
  '<rect x="60" y="20" width="70" height="120" fill="#9aa3b4"/>',
  '<rect x="190" y="112" width="70" height="28" fill="#2e90fa"/>',
  '<text x="95" y="154" font-size="10" text-anchor="middle">before 420ms</text>',
  '<text x="225" y="154" font-size="10" text-anchor="middle">after 95ms</text>',
  "</svg>",
].join("");

const sender = [
  "package webhooks",
  "",
  "import (",
  '\t"context"',
  '\t"math/rand"',
  '\t"time"',
  ")",
  "",
  "// Send delivers the event, and tries again after a failure.",
  "func (s *Sender) Send(ctx context.Context, event Event) error {",
  "\twait := 200 * time.Millisecond",
  "\tfor attempt := 0; ; attempt++ {",
  "\t\terr := s.post(ctx, event)",
  "\t\tif err == nil || attempt == 5 {",
  "\t\t\treturn err",
  "\t\t}",
  "\t\ttime.Sleep(wait + time.Duration(rand.Int63n(int64(wait)/5)))",
  "\t\twait *= 2",
  "\t}",
  "}",
  "",
].join("\n");

const architecture = [
  "# Architecture",
  "",
  "The service takes payments, and tells the shops of them over webhooks.",
  "",
  "## Webhooks",
  "",
  "A webhook that fails is sent again, up to five times:",
  "",
  "| Attempt | Waits |",
  "| --- | --- |",
  "| 1 | 200ms |",
  "| 2 | 400ms |",
  "| 3 | 800ms |",
  "",
  "```go",
  "err := sender.Send(ctx, event)",
  "```",
  "",
  "![Latency before and after the cache](latency.svg)",
  "",
  "See [the sender](../webhooks/sender.go), and [Go](https://go.dev/).",
  "",
].join("\n");

// A PDF with a line of text on each of its pages.
function pdfOf(lines: string[]): string {
  const objects = [
    "<< /Type /Catalog /Pages 2 0 R >>",
    `<< /Type /Pages /Kids [${lines.map((_, nth) => `${4 + nth * 2} 0 R`).join(" ")}] /Count ${lines.length} >>`,
    "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
  ];
  for (const line of lines) {
    const drawn = `BT /F1 24 Tf 72 700 Td (${line}) Tj ET`;
    objects.push(
      `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents ${objects.length + 2} 0 R >>`,
      `<< /Length ${drawn.length} >>\nstream\n${drawn}\nendstream`,
    );
  }
  // Where each object begins is told at the end.
  let file = "%PDF-1.4\n";
  const begins = objects.map((object, nth) => {
    const at = file.length;
    file += `${nth + 1} 0 obj\n${object}\nendobj\n`;
    return at;
  });
  const told = file.length;
  return [
    file,
    `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`,
    ...begins.map((at) => `${String(at).padStart(10, "0")} 00000 n \n`),
    `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${told}\n%%EOF\n`,
  ].join("");
}

// The files of a repository, by path. A text is the file, and a number how
// large a file is that has no text here.
const repository: Record<string, string | number> = {
  ".github/workflows/ci.yml":
    "on: [push]\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make test\n",
  ".gitignore": "bin/\n*.log\n",
  Makefile: "test:\n\tgo test ./...\n",
  "README.md":
    "# payments\n\nTakes payments, and tells the shops of them.\n\n- `make test` runs the tests.\n- `docs/` has how it is built.\n",
  "go.mod": "module example.com/payments\n\ngo 1.27\n",
  "cmd/server/main.go":
    'package main\n\nimport "example.com/payments/internal/server"\n\nfunc main() {\n\tserver.Run()\n}\n',
  "data/events.parquet": 220 * 1024 * 1024,
  "docs/README.md":
    "# Documents\n\n- [Architecture](architecture.md)\n- [메모](한글%20메모.md)\n",
  "docs/architecture.md": architecture,
  "docs/latency.svg": chart,
  "docs/report.pdf": pdfOf([
    "Webhook retries: report",
    "p95 latency: 420 ms before, 95 ms after",
  ]),
  "docs/한글 메모.md": "# 메모\n\n재시도는 다섯 번까지.\n",
  "internal/server/server.go":
    "package server\n\n// Run serves until it is told to stop.\nfunc Run() {}\n",
  "internal/server/server_test.go":
    'package server\n\nimport "testing"\n\nfunc TestRun(t *testing.T) {}\n',
  "logs/webhook-1207.log": Array.from(
    { length: 400 },
    (_, nth) =>
      `2026-12-07T23:${String(41 + Math.floor(nth / 24)).padStart(2, "0")}:${String(
        (nth * 7) % 60,
      ).padStart(
        2,
        "0",
      )} POST /hooks/shop-${(nth * 37) % 211} ${nth % 11 === 0 ? 503 : 200}`,
  ).join("\n"),
  // Lines that end as they do on Windows.
  "scripts/deploy.bat": "@echo off\r\nmake test\r\nmake deploy\r\n",
  "missed-events.txt": Array.from(
    { length: 37 },
    (_, nth) => `evt_${(1_207_000 + nth * 613).toString(36)}\n`,
  ).join(""),
  "webhooks/sender.go": sender,
  "webhooks/sender_test.go":
    'package webhooks\n\nimport "testing"\n\nfunc TestSendRetries(t *testing.T) {\n\tt.Parallel()\n}\n',
  // A directory with more entries than a page of a listing.
  ...Object.fromEntries(
    Array.from({ length: 460 }, (_, nth) => [
      `testdata/cases/case-${String(nth + 1).padStart(4, "0")}.json`,
      `{"amount": ${100 + nth}, "currency": "KRW"}\n`,
    ]),
  ),
};

// The workspace of each session that has one, by the session's ID.
export const workspaces = new Map<string, Map<string, Node>>();

function workspaceOf(session: string): Map<string, Node> {
  let nodes = workspaces.get(session);
  if (!nodes) {
    nodes = new Map<string, Node>();
    let nth = 0;
    for (const [path, content] of Object.entries(repository)) {
      const modified = began + (nth++ % 97) * 41 * 60 * 1000;
      above(nodes, path, modified);
      const bytes = typeof content === "string" ? new Blob([content]) : null;
      nodes.set(path, {
        type: "file",
        ...(bytes && { bytes }),
        size: bytes?.size ?? (content as number),
        modified,
      });
    }
    // The documentation example edits a separate set of Markdown files.
    // Keep its workspace in sync with the examples shown in Changes.
    for (const turn of turns.get(session) ?? []) {
      for (const item of turn.items ?? []) {
        if (item.type !== "tool_call" || item.status !== "completed") continue;
        for (const { path, new_text } of item.content ?? []) {
          if (!path?.startsWith("docs/api/") || !new_text) continue;
          const at =
            item.locations?.find((location) => location.path === path)?.line ??
            1;
          const bytes = new Blob([
            "# " +
              path.slice(9, -3) +
              "\n".repeat(Math.max(2, at - 1)) +
              new_text +
              "\n",
          ]);
          above(nodes, path, began);
          nodes.set(path, {
            type: "file",
            bytes,
            size: bytes.size,
            modified: began,
          });
        }
      }
    }
    nodes.set("latest", {
      type: "symlink",
      target: "docs/architecture.md",
      modified: began,
    });
    nodes.set("elsewhere", {
      type: "symlink",
      target: "/etc/hosts",
      modified: began,
    });
    workspaces.set(session, nodes);
  }
  return nodes;
}

// Makes the directories above the path that are missing.
function above(nodes: Map<string, Node>, path: string, modified: number) {
  const parts = path.split("/").slice(0, -1);
  for (let depth = 1; depth <= parts.length; depth++) {
    const directory = parts.slice(0, depth).join("/");
    if (!nodes.has(directory)) {
      nodes.set(directory, { type: "directory", modified });
    }
  }
}

// Whether the path is one below a workspace.
const inside = (path: string) =>
  path === "" ||
  path.split("/").every((part) => part !== "" && part !== "." && part !== "..");

// The version of a file: when it was changed, and how large it is.
const versionOf = (node: Node & { type: "file" }) =>
  `${node.modified}-${node.size}`;

// What a link names, if that is in the workspace.
function named(nodes: Map<string, Node>, node: Node): Node | undefined {
  return node.type === "symlink" ? nodes.get(node.target) : node;
}

// The entry of what the workspace has at the path.
function entryOf(nodes: Map<string, Node>, path: string): Entry {
  const node = nodes.get(path)!;
  const is = named(nodes, node);
  return {
    name: path.slice(path.lastIndexOf("/") + 1),
    type: is ? (is.type as Entry["type"]) : "symlink",
    ...(is?.type === "file" && { size: is.size, version: versionOf(is) }),
    modified_at: new Date((is ?? node).modified).toISOString(),
    ...(node.type === "symlink" && { target: node.target }),
  };
}

// The paths of what a directory holds: the directories first, and each
// kind by name.
function held(nodes: Map<string, Node>, directory: string): string[] {
  const prefix = directory === "" ? "" : `${directory}/`;
  const rank = (path: string) =>
    named(nodes, nodes.get(path)!)?.type === "directory" ? 0 : 1;
  const name = (path: string) => path.slice(prefix.length);
  return [...nodes.keys()]
    .filter(
      (path) => path.startsWith(prefix) && !name(path).includes("/") && path,
    )
    .sort(
      (a, b) =>
        rank(a) - rank(b) ||
        (name(a).toLowerCase() < name(b).toLowerCase()
          ? -1
          : name(a).toLowerCase() > name(b).toLowerCase()
            ? 1
            : name(a) < name(b)
              ? -1
              : 1),
    );
}

// The bytes of a file: its own, or as many bytes as it is large, of which
// the first megabytes are made here.
function contentOf(node: Node & { type: "file" }): Blob {
  return (
    node.bytes ??
    new Blob([new Uint8Array(Math.min(node.size, 4 * 1024 * 1024))])
  );
}

// Answers the requests about the workspace of a session.
export const browse: Handler = async (url, init) => {
  const asked = /^\/v1\/sessions\/([^/]+)\/workspace(\/[a-z]+)?$/.exec(
    url.pathname,
  );
  if (!asked) return null;
  const session = sessions.find((other) => other.id === asked[1]);
  if (!session) return notFound("no such resource");
  const method = init?.method ?? "GET";
  if (method !== "GET" && !actsIn(me, session)) return forbidden();
  if (session.ended_at) {
    return refused(409, "session_ended", "the session has ended");
  }
  if (!session.sandbox || session.sandbox === "lost") {
    return refused(409, "no_sandbox", "the session has no sandbox");
  }
  // A request wakes the sandbox.
  if (session.sandbox === "asleep") {
    session.sandbox = "awake";
    changed(session);
  }
  const nodes = workspaceOf(session.id);
  const what = asked[2] ?? "";
  const path = url.searchParams.get("path") ?? "";
  const invalid = () =>
    refused(400, "invalid_request", "path must be a path below the workspace");
  const missing = () => notFound("no such resource");
  if (!inside(path)) return invalid();
  const node = path === "" ? undefined : nodes.get(path);
  const at = node && named(nodes, node);
  const headers = new Headers(init?.headers);

  if (method === "GET" && what === "") {
    if (path !== "" && !at) return missing();
    if (at && at.type !== "directory") {
      return refused(
        400,
        "not_a_directory",
        "the path does not name a directory",
      );
    }
    const directory = node?.type === "symlink" ? node.target : path;
    const all = held(nodes, directory);
    const limit = Number(url.searchParams.get("limit") ?? 200);
    const after = url.searchParams.get("after");
    const from = after ? all.indexOf(after) + 1 : 0;
    const page = all.slice(from, from + limit);
    return Response.json({
      entries: page.map((each) => entryOf(nodes, each)),
      ...(from + limit < all.length && { next: page.at(-1) }),
    });
  }
  if (method === "GET" && what === "/search") {
    const wanted = (url.searchParams.get("query") ?? "").toLowerCase();
    if (!wanted) return invalid();
    const limit = Number(url.searchParams.get("limit") ?? 100);
    const name = (each: string) =>
      each.slice(each.lastIndexOf("/") + 1).toLowerCase();
    const found = [...nodes.keys()]
      .filter((each) => name(each).includes(wanted))
      .sort(
        (a, b) =>
          Number(!name(a).startsWith(wanted)) -
            Number(!name(b).startsWith(wanted)) ||
          a.split("/").length - b.split("/").length ||
          (a < b ? -1 : 1),
      );
    return Response.json({
      entries: found
        .slice(0, limit)
        .map((each) => ({ ...entryOf(nodes, each), path: each })),
      truncated: found.length > limit,
    });
  }
  if (method === "GET" && what === "/content") {
    if (!at) return missing();
    if (at.type !== "file") {
      return refused(400, "is_a_directory", "the path names a directory");
    }
    const whole = contentOf(at);
    const range = /^bytes=(\d+)-(\d*)$/.exec(headers.get("range") ?? "");
    const common = { etag: `"${versionOf(at)}"`, "accept-ranges": "bytes" };
    if (!range) return new Response(whole, { headers: common });
    const first = Number(range[1]);
    if (first >= at.size) {
      return Response.json(
        { code: "invalid_range", message: "the file has nothing in the range" },
        { status: 416, headers: { "content-range": `bytes */${at.size}` } },
      );
    }
    const last = Math.min(
      range[2] ? Number(range[2]) : at.size - 1,
      at.size - 1,
    );
    return new Response(whole.slice(first, last + 1), {
      status: 206,
      headers: {
        ...common,
        "content-range": `bytes ${first}-${last}/${at.size}`,
      },
    });
  }
  if (method === "GET" && what === "/archive") {
    if (path !== "" && at?.type !== "directory") {
      return at
        ? refused(400, "not_a_directory", "the path does not name a directory")
        : missing();
    }
    const prefix = path === "" ? "" : `${path}/`;
    const top =
      path === "" ? "workspace" : path.slice(path.lastIndexOf("/") + 1);
    const packed: [string, Uint8Array][] = [];
    for (const [each, file] of nodes) {
      if (file.type === "file" && each.startsWith(prefix)) {
        packed.push([
          `${top}/${each.slice(prefix.length)}`,
          new Uint8Array(await contentOf(file).arrayBuffer()),
        ]);
      }
    }
    return new Response(zipped(packed), {
      headers: { "content-type": "application/zip" },
    });
  }

  if (method === "PUT" && what === "/content") {
    if (path === "") return invalid();
    if (at?.type === "directory") {
      return refused(400, "is_a_directory", "the path names a directory");
    }
    const had = at?.type === "file" ? at : undefined;
    const version = headers.get("if-match")?.replace(/^"|"$/g, "");
    if (headers.get("if-none-match") === "*" && node) {
      return refused(409, "exists", "something is at the path already");
    }
    if (version && (!had || versionOf(had) !== version)) {
      return refused(
        412,
        "file_changed",
        "the file is not at the version that the request names",
      );
    }
    const bytes = await new Response(init?.body as BodyInit).blob();
    const modified = Math.max(Date.now(), (had?.modified ?? 0) + 1);
    above(nodes, path, modified);
    nodes.set(path, { type: "file", bytes, size: bytes.size, modified });
    return Response.json(entryOf(nodes, path), { status: had ? 200 : 201 });
  }
  if (method === "PUT" && what === "/directory") {
    if (path === "") return invalid();
    if (at && at.type !== "directory") {
      return refused(
        400,
        "not_a_directory",
        "the path does not name a directory",
      );
    }
    if (!at) {
      above(nodes, `${path}/x`, Date.now());
    }
    return Response.json(entryOf(nodes, path), { status: at ? 200 : 201 });
  }
  if (method === "POST" && what === "/move") {
    const { from, to } = JSON.parse(String(init?.body)) as {
      from: string;
      to: string;
    };
    if (!from || !to || !inside(from) || !inside(to)) return invalid();
    if (to.startsWith(`${from}/`)) return invalid();
    if (!nodes.has(from)) return missing();
    if (nodes.has(to)) {
      return refused(409, "exists", "something is at the path already");
    }
    above(nodes, to, Date.now());
    for (const [each, moved] of [...nodes]) {
      if (each === from || each.startsWith(`${from}/`)) {
        nodes.delete(each);
        nodes.set(to + each.slice(from.length), moved);
      }
    }
    return Response.json(entryOf(nodes, to));
  }
  if (method === "DELETE" && what === "") {
    if (path === "") return invalid();
    if (!node) return missing();
    for (const each of [...nodes.keys()]) {
      if (each === path || each.startsWith(`${path}/`)) nodes.delete(each);
    }
    return new Response(null, { status: 204 });
  }
  return missing();
};

// The files as a ZIP file that stores them as they are.
function zipped(files: [string, Uint8Array][]): Blob {
  const encoder = new TextEncoder();
  const parts: Uint8Array[] = [];
  const central: Uint8Array[] = [];
  let offset = 0;
  const record = (fields: number[]) => {
    const view = new DataView(new ArrayBuffer(fields.length * 4));
    let at = 0;
    // A pair is a value and how many bytes it has.
    for (let nth = 0; nth < fields.length; nth += 2) {
      if (fields[nth + 1] === 2) view.setUint16(at, fields[nth]!, true);
      else view.setUint32(at, fields[nth]!, true);
      at += fields[nth + 1]!;
    }
    return new Uint8Array(view.buffer, 0, at);
  };
  for (const [path, content] of files) {
    const name = encoder.encode(path);
    const sum = crc(content);
    const size = content.length;
    // 0x0800: the name is UTF-8.
    const shared = [0x0800, 2, 0, 2, 0, 2, 0x21, 2, sum, 4, size, 4, size, 4];
    const local = record([
      0x04034b50,
      4,
      20,
      2,
      ...shared,
      name.length,
      2,
      0,
      2,
    ]);
    parts.push(local, name, content);
    central.push(
      record([
        0x02014b50,
        4,
        20,
        2,
        20,
        2,
        ...shared,
        name.length,
        2,
        0,
        2,
        0,
        2,
        0,
        2,
        0,
        2,
        0,
        4,
        offset,
        4,
      ]),
      name,
    );
    offset += local.length + name.length + size;
  }
  const listed = central.reduce((sum, part) => sum + part.length, 0);
  const end = record([
    0x06054b50,
    4,
    0,
    2,
    0,
    2,
    files.length,
    2,
    files.length,
    2,
    listed,
    4,
    offset,
    4,
    0,
    2,
  ]);
  return new Blob([...parts, ...central, end] as BlobPart[], {
    type: "application/zip",
  });
}

// The CRC-32 of the bytes, as a ZIP file has it of each file.
function crc(content: Uint8Array): number {
  let sum = ~0;
  for (const byte of content) {
    sum ^= byte;
    for (let bit = 0; bit < 8; bit++) {
      sum = (sum >>> 1) ^ (0xedb88320 & -(sum & 1));
    }
  }
  return ~sum >>> 0;
}
