// The mock Supervisor. It answers the web UI's requests from memory, with the
// paths, status codes, permissions and events of the real API
// (docs/src/content/docs/reference/api), so that the web UI is written
// against the real thing. The tests and a development server without an API
// use it; a build does not.

import { uuid7, copy } from "./util.js";
import { seed, PERMISSIONS, IDLE, TOOLS } from "./seed.js";
import { script } from "./scripts.js";
import { add as addItem, assemble } from "./items.js";
import { bytesOf } from "./files.js";
import * as workspace from "./workspace.js";

// The mock's settings.
export const mock = {
  // What the next turn plays: "auto", "queue", "queue_full", "expire",
  // "approval" (a harness that asks a person before it acts), or a script
  // from scripts.js. It goes back to "auto" once used.
  scenario: "auto",
  // How fast the agents work: 1 is their usual pace, 0 is at once.
  speed: 1,
  // Whether a worker has room for a sandbox that is woken for its files.
  room: true,
};

let db;
let eventsOf;
let watchers;
let approvalsOf;
// The surfaces that a turn's agent waits on, by turn ID and then surface ID.
let surfacesOf;
let serversOf;
let runs;
let feeds;
let told;
// Uploaded files, by attachment ID.
let uploads;
// When the files of a session's sandbox were last read or written, by
// session ID.
let used;
let telling = 0;
let serial = 0;

const iso = () => new Date().toISOString();
const LAST = new Set([
  "turn.completed",
  "turn.failed",
  "turn.cancelled",
  "turn.expired",
]);

// ---- Errors ---------------------------------------------------------------

class Refusal extends Error {
  constructor(status, code, message, headers = {}) {
    super(message);
    this.response = { status, headers, body: { code, message } };
  }
}
const refuse = (status, code, message, headers) => {
  throw new Refusal(status, code, message, headers);
};
const notFound = () => refuse(404, "not_found", "no such resource");
const invalid = (message) => refuse(400, "invalid_request", message);
const lacks = (permission) =>
  refuse(
    403,
    "forbidden",
    `the caller does not have the ${permission} permission in the project`,
  );

// ---- Callers and permissions ----------------------------------------------

// identify returns a request's caller. A mock token is the key of an account
// of the mock identity provider.
function identify(token) {
  if (!db.config.idp) return { id: undefined, groups: [], admin: true };
  const account = Object.hasOwn(db.accounts, token) ? db.accounts[token] : null;
  if (!account)
    refuse(
      401,
      "unauthenticated",
      "a valid bearer token from this installation's identity provider is required",
      { "WWW-Authenticate": "Bearer" },
    );
  let user = db.users.find((other) => other.subject === account.subject);
  if (!user) {
    user = {
      id: uuid7(),
      subject: account.subject,
      username: account.username,
      display_name: account.display_name,
      created_at: iso(),
    };
    db.users.push(user);
    // A member that was added by username before the user's first request
    // becomes that user.
    for (const member of db.members) {
      if (
        member.user &&
        !member.user.id &&
        member.user.username === user.username
      )
        member.user = { id: user.id };
    }
  }
  return {
    id: user.id,
    subject: account.subject,
    username: account.username,
    display_name: account.display_name,
    groups: account.groups,
    admin: account.groups.some((group) => db.config.admins.includes(group)),
  };
}

function allowed(who) {
  if (
    !who.admin &&
    db.config.users.length &&
    !who.groups.some((group) => db.config.users.includes(group))
  ) {
    refuse(
      403,
      "forbidden",
      "the caller is not in any group that may use this installation",
    );
  }
}

function permissionsOf(projectID, who) {
  const set = new Set();
  for (const member of db.members) {
    if (member.project_id !== projectID) continue;
    const theirs = member.user
      ? member.user.id && member.user.id === who.id
      : who.groups.includes(member.group);
    if (!theirs) continue;
    const granted = member.role
      ? db.roles.find((role) => role.name === member.role).permissions
      : member.permissions;
    for (const permission of granted) set.add(permission);
  }
  return PERMISSIONS.filter((permission) => set.has(permission));
}

// held returns the caller's permissions in the project. A caller that is not
// a member gets 404, as if the project did not exist.
function held(who, projectID) {
  const permissions = permissionsOf(projectID, who);
  if (!permissions.length) notFound();
  return permissions;
}

function may(who, projectID, permission) {
  if (who.admin) return;
  if (!held(who, projectID).includes(permission)) lacks(permission);
}

function administrator(who) {
  if (!who.admin)
    refuse(403, "forbidden", "only installation administrators can do this");
}

// mayWith checks an act on a session, or on its turn that sender created.
function mayWith(who, session, sender, act) {
  if (who.admin) return;
  const agent = one(db.agents, session.agent_id);
  const permissions = held(who, agent.project_id);
  let needed = "sessions.run";
  if (act === "reads" && session.created_by !== who.id)
    needed = "sessions.view_all";
  else if (act === "sends" && session.created_by !== who.id)
    refuse(
      403,
      "forbidden",
      "only the session's creator can send messages to it",
    );
  else if (act === "controls" && sender !== who.id)
    needed = "sessions.control_all";
  else if (
    (act === "ends" || act === "retitles") &&
    session.created_by !== who.id
  )
    needed = "sessions.control_all";
  if (!permissions.includes(needed)) lacks(needed);
}

// ---- Helpers --------------------------------------------------------------

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function one(list, id) {
  const found = UUID.test(id) && list.find((record) => record.id === id);
  if (!found) notFound();
  return found;
}

// decode checks a request body as the API does: it must be an object, and a
// field that the endpoint does not know is an error.
function decode(body, known, optional = false) {
  if (body == null) {
    if (optional) return {};
    refuse(400, "invalid_request", "request body is required");
  }
  if (
    typeof body !== "object" ||
    Array.isArray(body) ||
    Object.keys(body).some((key) => !known.includes(key))
  ) {
    invalid("request body is not valid JSON for this endpoint");
  }
  return body;
}

function text(value, absent = "") {
  if (value == null) return absent;
  if (typeof value !== "string")
    invalid("request body is not valid JSON for this endpoint");
  return value;
}

const SLUG = /^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$/;
function checkSlug(slug) {
  if (!slug) invalid("slug is required");
  if (!SLUG.test(slug))
    invalid(
      "slug must be 1 to 63 lowercase letters, digits and hyphens, beginning with a letter and not ending with a hyphen",
    );
}

function page(query, name, absent, most) {
  const value = query.get(name);
  if (value == null || value === "") return absent;
  const number = Number(value);
  if (!Number.isInteger(number) || number < 1 || number > most)
    invalid(`${name} must be a number from 1 to ${most}`);
  return number;
}

// granted validates the asked permissions and returns the set that they
// grant, implied ones included, in their canonical order.
function granted(asked) {
  if (!Array.isArray(asked))
    invalid("request body is not valid JSON for this endpoint");
  for (const permission of asked) {
    if (!PERMISSIONS.includes(permission))
      invalid(
        `unknown permission "${permission}"; the permissions are ${PERMISSIONS.join(", ")}`,
      );
  }
  return PERMISSIONS.filter(
    (permission) =>
      permission === "project.view" ||
      asked.includes(permission) ||
      (permission === "sessions.view_all" &&
        asked.includes("sessions.control_all")),
  );
}

// ---- Representations ------------------------------------------------------

function memberRecord(member) {
  const record = { id: member.id, project_id: member.project_id };
  if (member.user) {
    const user =
      member.user.id && db.users.find((other) => other.id === member.user.id);
    record.user = user
      ? {
          id: user.id,
          username: user.username,
          display_name: user.display_name,
        }
      : { username: member.user.username };
  } else {
    record.group = member.group;
  }
  record.role = member.role || "custom";
  if (!member.role) record.permissions = member.permissions;
  Object.assign(record, {
    created_at: member.created_at,
    updated_at: member.updated_at,
    updated_by: member.updated_by,
  });
  return record;
}

// headerRecords returns headers as the API shows them: a value as is, and a
// secret only by where it is kept.
const headerRecords = (headers) =>
  headers.map((header) =>
    header.sealed
      ? { name: header.name, secret: { stored: true } }
      : header.at
        ? { name: header.name, secret: { ...header.at } }
        : { name: header.name, value: header.value },
  );

function providerRecord(provider) {
  const record = {
    id: provider.id,
    project_id: provider.project_id,
    name: provider.name,
    url: provider.url,
    created_at: provider.created_at,
    updated_at: provider.updated_at,
  };
  if (provider.headers?.length)
    record.headers = headerRecords(provider.headers);
  if (provider.api_key_at) record.api_key = provider.api_key_at;
  else if (provider.api_key_sealed) record.api_key = { stored: true };
  return record;
}

function mcpServerRecord(server) {
  const record = {
    id: server.id,
    project_id: server.project_id,
    slug: server.slug,
    name: server.name,
    url: server.url,
    transport: server.transport,
    created_at: server.created_at,
    updated_at: server.updated_at,
  };
  if (server.headers.length) record.headers = headerRecords(server.headers);
  if (server.tools) {
    record.tools = server.tools;
    record.tools_listed_at = server.tools_listed_at ?? server.updated_at;
  }
  return record;
}

// mcpOf returns the IDs of the MCP servers for a session's next turn: its
// agent's, with what the session turned on or off, in the order of the
// project's servers.
function mcpOf(session) {
  const agent = db.agents.find((other) => other.id === session.agent_id);
  const chosen = session.mcp || {};
  return db.mcpServers
    .filter((server) => server.project_id === agent.project_id)
    .filter((server) =>
      server.id in chosen
        ? chosen[server.id]
        : (agent.mcp_servers || []).includes(server.id),
    )
    .map((server) => server.id);
}

function storeRecord(store) {
  return {
    id: store.id,
    project_id: store.project_id,
    name: store.name,
    kind: store.kind,
    settings: store.settings,
    credential: { stored: true },
    created_at: store.created_at,
    updated_at: store.updated_at,
  };
}

// sessionRecord returns a session with its newest turn, without the turn's
// text, attachments and items.
function sessionRecord(session) {
  const { allowed: _, mcp: ____, ...record } = session;
  if (!session.ended_at) {
    const servers = mcpOf(session);
    if (servers.length) record.mcp_servers = servers;
  }
  const newest = db.turns
    .filter((turn) => turn.session_id === session.id)
    .sort((a, b) => b.seq - a.seq)[0];
  if (newest) {
    const {
      text: __,
      attachments: _____,
      items: ___,
      ...shown
    } = turnRecord(newest);
    record.last_turn = shown;
  }
  return record;
}

// fileName returns the name under which an uploaded file is kept: the last
// element of the given path, without control characters and leading dots.
function fileName(given) {
  const last = String(given ?? "")
    .split(/[\\/]/)
    .pop();
  const printable = [...last].filter((character) => {
    const code = character.codePointAt(0);
    return code > 0x1f && (code < 0x7f || code > 0x9f);
  });
  return printable.join("").trim().replace(/^\.+/, "").trim();
}

// uniqueNames renames repeated names so that all differ: a second
// "report.pdf" becomes "report (2).pdf".
function uniqueNames(names) {
  const taken = new Set();
  return names.map((name) => {
    const dot = name.lastIndexOf(".");
    const [stem, extension] =
      dot > 0 ? [name.slice(0, dot), name.slice(dot)] : [name, ""];
    let unique = name;
    for (let n = 2; taken.has(unique); n++)
      unique = `${stem} (${n})${extension}`;
    taken.add(unique);
    return unique;
  });
}

// carried returns the attachments of a turn's message, in order, as a turn
// lists them.
function carried(turn) {
  return db.attachments
    .filter((attachment) => attachment.turn_id === turn.id)
    .sort((a, b) => a.position - b.position)
    .map(({ id, name, media_type, size }) => ({ id, name, media_type, size }));
}

// turnRecord returns a turn with its attachments and its items, which exist
// once the turn has ended, and, while it has not, the approval requests and
// surfaces that wait for an answer.
function turnRecord(turn) {
  const record = { ...turn, items: db.items.get(turn.id) || [] };
  const files = carried(turn);
  if (files.length) record.attachments = files;
  if (!turn.ended_at) {
    const waiting = [...(approvalsOf.get(turn.id)?.values() || [])]
      .filter((asked) => !asked.answered && !asked.resolved)
      .map((asked) => asked.request);
    if (waiting.length) record.approvals = waiting;
    const asking = [...(surfacesOf.get(turn.id)?.values() || [])]
      .filter((asked) => !asked.answer)
      .map((asked) => asked.id);
    if (asking.length) record.surfaces = asking;
  }
  return record;
}

// ---- Model providers and secret stores --------------------------------------

// endpoint checks the URL of an endpoint. secrets says where the secrets of
// the endpoint go instead of the URL.
function endpoint(address, secrets) {
  let parsed;
  try {
    parsed = new URL(address);
  } catch {
    parsed = null;
  }
  if (
    !parsed ||
    !["http:", "https:"].includes(parsed.protocol) ||
    !parsed.hostname
  )
    invalid("url must be a URL that begins with http:// or https://");
  if (parsed.username || parsed.password)
    invalid("url must not contain a user name or password; " + secrets);
  if (
    parsed.search ||
    parsed.hash ||
    address.includes("?") ||
    address.includes("#")
  )
    invalid("url must not have a query or fragment");
  // A sandbox's egress policy names hosts, not IP addresses. A loopback
  // address stands for the local host, as localhost does.
  const host = parsed.hostname.replace(/^\[|\]$/g, "");
  if (
    (/^[\d.]+$/.test(host) && !host.startsWith("127.")) ||
    (host.includes(":") && host !== "::1")
  )
    invalid("url must have a host name, not an IP address");
}

const SEGMENTS = /^[^/]+(\/[^/]+)*$/;
const plainPath = (path) =>
  SEGMENTS.test(path) &&
  !path.split("/").some((segment) => segment === "." || segment === "..");

const HEADER_NAME = /^[!#$%&'*+\-.^_`|~0-9a-z]+$/;
const URI_HEADER_NAME = /^[a-z0-9._~-]+$/;
const RESERVED_HEADERS = [
  "connection",
  "content-length",
  "expect",
  "host",
  "keep-alive",
  "proxy-authenticate",
  "proxy-authorization",
  "proxy-connection",
  "te",
  "trailer",
  "transfer-encoding",
  "upgrade",
];
const bytes = (value) => new TextEncoder().encode(value).length;

// secretOf checks a request's secret, named by its place in the body, and
// returns it as stored: {sealed} for one that Aviary keeps, {at} for one in
// a secret store of the project. {"stored": true} keeps the record's secret,
// if it had one; keeps says whether the request may keep stored secrets,
// which it may only while the URL stays the same. A sealed secret that
// begins with "wrong" is the wrong one.
function secretOf(secret, where, projectID, { had = false, keeps = false }) {
  const shape =
    `${where} must be {"value": "…"} for a secret that Aviary stores, {"store": "…", "path": "…", "key": "…"} ` +
    `for one in a secret store of the project, or {"stored": true} for the one that is stored`;
  if (
    typeof secret !== "object" ||
    Object.keys(secret).some(
      (field) => !["value", "store", "path", "key", "stored"].includes(field),
    )
  )
    invalid("request body is not valid JSON for this endpoint");
  const fields = Object.keys(secret).filter((field) => secret[field]);
  if (fields.length === 1 && fields[0] === "stored") {
    if (!had) invalid(`${where} has no stored secret to keep`);
    if (!keeps) invalid(`${where} must be given again: the URL changed`);
    return { sealed: true };
  }
  if (fields.length === 1 && fields[0] === "value") {
    return { sealed: true, wrong: text(secret.value).startsWith("wrong") };
  }
  if (
    fields.length !== 3 ||
    !fields.includes("store") ||
    !fields.includes("path") ||
    !fields.includes("key")
  )
    invalid(shape);
  const store =
    UUID.test(secret.store) &&
    db.stores.find(
      (other) => other.id === secret.store && other.project_id === projectID,
    );
  if (!store)
    invalid(`${where}.store must be the ID of a secret store of the project`);
  // Read the secret once, so that one that cannot be read is reported now
  // and not during a turn. The mock store has no secret below "missing", and
  // no key named "none".
  const cannot = (why) =>
    invalid(`cannot read ${where} from the secret store: ${why}`);
  if (!plainPath(secret.path))
    cannot(
      "path must be a secret path below the mount, such as team/model, without empty or dot segments",
    );
  if (secret.path.split("/").includes("missing")) cannot("secret not found");
  if (secret.key === "none") cannot("secret has no such key");
  return { at: { store: secret.store, path: secret.path, key: secret.key } };
}

// headersOf checks an endpoint's headers and returns them as stored: names in
// lower case, each with its trimmed value or its secret. had are the
// endpoint's current headers, and keeps says whether the request may keep
// their stored secrets. A provider takes its key in api_key, not in an
// authorization header.
function headersOf(
  given,
  { projectID, had = [], keeps = false, authorization = false },
) {
  if (given == null) return [];
  if (!Array.isArray(given))
    invalid("request body is not valid JSON for this endpoint");
  if (given.length > 20) invalid("headers must be at most 20");
  const headers = [];
  let size = 0;
  given.forEach((header, index) => {
    const at = `headers[${index}]`;
    const {
      name: named,
      value: valued,
      secret,
    } = decode(header ?? {}, ["name", "value", "secret"]);
    const name = text(named).toLowerCase();
    if (!HEADER_NAME.test(name))
      invalid(at + ".name must be the name of an HTTP header");
    if (!URI_HEADER_NAME.test(name))
      invalid(
        at +
          ".name must have only letters, digits, hyphens, dots, underscores and tildes",
      );
    if (name === "authorization" && !authorization)
      invalid(
        at +
          ".name must not be authorization; set the endpoint's key in api_key",
      );
    if (
      RESERVED_HEADERS.includes(name) ||
      name.startsWith("x-aviary-") ||
      name.startsWith("x-envoy-") ||
      name.startsWith("mcp-")
    )
      invalid(`${at}.name must not be ${name}, which is reserved`);
    if (headers.some((other) => other.name === name))
      invalid(`${at}.name must not be ${name}, which another header has`);
    if (secret != null) {
      if (valued != null) invalid(`${at} must have a value or a secret`);
      const before = had.find((other) => other.name === name);
      const kept = secretOf(secret, `${at}.secret`, projectID, {
        had: !!before?.sealed,
        keeps,
      });
      size += bytes(name) + 64;
      headers.push({ name, ...kept });
      return;
    }
    const value = text(valued).replace(/^[ \t]+|[ \t]+$/g, "");
    const plain = [...value].every((character) => {
      const code = character.codePointAt(0);
      return code === 9 || (code >= 32 && code !== 127);
    });
    if (!value || !plain)
      invalid(at + ".value must be the value of an HTTP header, and not empty");
    size += bytes(name) + bytes(value);
    headers.push({ name, value });
  });
  if (size > 8192)
    invalid(
      "the names and values of headers must be at most 8192 bytes together",
    );
  return headers;
}

function readProvider(body, projectID, existing) {
  const request = decode(body, ["name", "url", "headers", "api_key"]);
  if (!text(request.name)) invalid("name is required");
  return { name: request.name, ...providerAt(request, projectID, existing) };
}

// providerAt checks the URL, headers and key of a project provider, and
// returns them as stored. An existing provider keeps its stored secrets
// while its URL stays the same.
function providerAt(request, projectID, existing) {
  endpoint(text(request.url), "set the endpoint's key in api_key");
  const keeps = !!existing && existing.url === request.url;
  const read = {
    url: request.url,
    headers: headersOf(request.headers, {
      projectID,
      had: existing?.headers,
      keeps,
    }),
  };
  const key = request.api_key;
  if (key == null) return read;
  const kept = secretOf(key, "api_key", projectID, {
    had: !!existing?.api_key_sealed,
    keeps,
  });
  if (kept.sealed) read.api_key_sealed = kept.wrong ? "wrong" : true;
  else read.api_key_at = kept.at;
  return read;
}

const TRANSPORTS = ["http", "sse"];

// mcpServerAt checks what a request sets on a project MCP server, besides its
// slug, and returns it as stored. An existing server keeps its stored
// secrets while its URL stays the same.
function mcpServerAt(request, projectID, existing) {
  endpoint(text(request.url), "set the server's secrets in its headers");
  if (!TRANSPORTS.includes(request.transport))
    invalid('transport must be "http" for Streamable HTTP, or "sse"');
  const keeps = !!existing && existing.url === request.url;
  return {
    name: text(request.name),
    url: request.url,
    transport: request.transport,
    headers: headersOf(request.headers, {
      projectID,
      had: existing?.headers,
      keeps,
      authorization: true,
    }),
  };
}

// toolsAt asks the MCP server at address for its tools, with the headers.
// The mock servers answer by the request: a host under ".invalid" is not
// reached, a secret that begins with "wrong" is rejected, a host that begins
// with "auth." rejects a request without authorization, a host that begins
// with "www." answers with a web page, a URL that ends in /sse answers
// Streamable HTTP with 405, and one that ends in /mcp answers SSE with 405.
function toolsAt(address, transport, headers) {
  const at = new URL(address);
  if (at.hostname.endsWith(".invalid"))
    return {
      reached: false,
      reason: "the server cannot be reached",
      duration_ms: 5004,
    };
  const answered = { reached: true, status: 200, duration_ms: 230 };
  const path = at.pathname.replace(/\/$/, "");
  if (headers.some((header) => header.wrong)) answered.status = 401;
  else if (
    at.hostname.startsWith("auth.") &&
    !headers.some((header) => header.name === "authorization")
  )
    answered.status = 401;
  else if (at.hostname.startsWith("www."))
    answered.reason = "the server does not answer as an MCP server does";
  else if (transport === "http" && path.endsWith("/sse")) answered.status = 405;
  else if (transport === "sse" && path.endsWith("/mcp")) answered.status = 405;
  else {
    const listed = TOOLS[at.hostname] ?? [
      ["echo", "Answer with what it is given."],
    ];
    answered.tools = listed.map(([name, description]) => ({
      name,
      description,
    }));
  }
  return answered;
}

function readStore(body) {
  const request = decode(body, ["name", "kind", "settings", "credential"]);
  if (!text(request.name)) invalid("name is required");
  if (!request.credential || !request.credential.value)
    invalid("credential.value is required: the store's login credential");
  if (!db.config.secretStoreKinds.includes(request.kind))
    invalid("kind must be one of: " + db.config.secretStoreKinds.join(", "));
  const settings = request.settings;
  const wrong = (why) => invalid("settings: " + why);
  if (
    !settings ||
    typeof settings !== "object" ||
    Array.isArray(settings) ||
    Object.keys(settings).some(
      (key) => !["address", "mount", "role_id"].includes(key),
    )
  ) {
    wrong("expected an object with address, mount and role_id");
  }
  let address;
  try {
    address = new URL(settings.address);
  } catch {
    address = null;
  }
  if (
    !address ||
    !["http:", "https:"].includes(address.protocol) ||
    !address.hostname
  )
    wrong("address must be an http:// or https:// URL");
  if (address.username || address.password)
    wrong("address must not contain a user name or password");
  if (
    (address.pathname && address.pathname !== "/") ||
    address.search ||
    address.hash
  )
    wrong("address must not have a path, query or fragment");
  if (!settings.role_id) wrong("role_id is required");
  if (!settings.mount || !plainPath(settings.mount))
    wrong(
      "mount is required: a path such as secret, without empty or dot segments",
    );
  const port = address.port || (address.protocol === "https:" ? "443" : "80");
  const hosts = db.config.secretStoreHosts;
  const listed =
    hosts.includes("*") ||
    hosts.includes(`${address.hostname}:${port}`) ||
    (hosts.includes(address.hostname) && ["443", "80"].includes(port));
  if (!listed) wrong("host is not in supervisor.secretStores.allowedHosts");
  // The Supervisor logs in to the store before it accepts it. The mock store
  // rejects the credential "wrong".
  if (request.credential.value === "wrong")
    invalid("login failed: store returned status 400");
  return {
    name: request.name,
    kind: request.kind,
    settings: copy(settings),
    credential: "sealed",
  };
}

// ---- Turns ----------------------------------------------------------------

function emit(turnID, type, data) {
  if (!eventsOf.has(turnID)) eventsOf.set(turnID, []);
  eventsOf.get(turnID).push({
    id: `${Date.now()}-${serial++}`,
    type,
    data: JSON.stringify(data),
  });
  for (const watcher of [...(watchers.get(turnID) || [])])
    queueMicrotask(watcher);
  changed();
}

// ---- Changes --------------------------------------------------------------

// changed sends the change streams the current state of every session that
// changed since they last received it. Changes that come together are sent
// once.
function changed() {
  if (telling || !told) return;
  telling = setTimeout(() => {
    telling = 0;
    for (const session of db.sessions) {
      const data = JSON.stringify(sessionRecord(session));
      if (told.get(session.id) === data) continue;
      told.set(session.id, data);
      const project = db.agents.find(
        (agent) => agent.id === session.agent_id,
      ).project_id;
      for (const feed of [...feeds]) {
        if (feed.project === project && feed.sees(session))
          feed.onEvent({ type: "session", data });
      }
    }
  }, 40);
}

// last returns the event that reports how an ended turn ended.
function last(turn) {
  switch (turn.state) {
    case "completed":
      return [
        "turn.completed",
        {
          stop_reason: turn.stop_reason,
          ...(turn.usage ? { usage: turn.usage } : {}),
        },
      ];
    case "failed":
      return ["turn.failed", turn.failure];
    case "cancelled":
      return ["turn.cancelled", {}];
    default:
      return ["turn.expired", {}];
  }
}

function end(turn, state, more = {}) {
  Object.assign(turn, { state, ended_at: iso() }, more);
  db.items.set(turn.id, assemble(eventsOf.get(turn.id) || []));
  runs.delete(turn.id);
  emit(turn.id, ...last(turn));
}

class Cancelled extends Error {}
class Failed extends Error {
  constructor(reason, message, endsSession) {
    super(message);
    this.failure = { reason, message };
    this.endsSession = endsSession;
  }
}

const OPTIONS = {
  opencode: () => [
    { id: "once", kind: "allow_once", name: "Allow once" },
    { id: "always", kind: "allow_always", name: "Always allow" },
    { id: "reject", kind: "reject_once", name: "Reject" },
  ],
  codex: (call) => [
    { id: "allow_once", kind: "allow_once", name: "Yes, proceed" },
    {
      id: "accept_execpolicy_amendment",
      kind: "allow_always",
      name: `Yes, and don't ask again for commands that start with \`${call.input?.command || call.title}\``,
    },
    {
      id: "cancel",
      kind: "reject_once",
      name: "No, and tell Codex what to do differently",
    },
  ],
};

const callID = () =>
  "call_" +
  Array.from(
    { length: 26 },
    () => "abcdefghijklmnopqrstuvwxyz234567"[Math.floor(Math.random() * 32)],
  ).join("");
const relative = (path) => path.replace(/^\/home\/workspace\//, "");
const base = (path) => path.split("/").pop();

// rootOf returns a session's workspace: the files of its sandbox. Until the
// agent has worked in the session, it has only what was uploaded to it.
function rootOf(session) {
  const agent = db.agents.find((other) => other.id === session.agent_id);
  const worked = db.turns.some(
    (turn) => turn.session_id === session.id && turn.started_at,
  );
  return workspace.workspaceOf(session, agent, Date.now(), worked);
}

// did changes the workspace files as an agent's tool call does: an edit
// changes its file, and the tests leave their coverage.
async function did(session, _agent, spec) {
  const root = rootOf(session);
  const now = Date.now();
  if (spec.kind === "edit" && spec.path) {
    await workspace.edit(
      root,
      relative(spec.path),
      spec.before,
      spec.after,
      now,
    );
  }
  if (spec.command === "npm test") {
    const summary = JSON.stringify(
      { total: { lines: { pct: 91.4 }, branches: { pct: 84.2 } } },
      null,
      2,
    );
    workspace.write(
      root,
      "coverage/coverage-summary.json",
      new Blob([summary + "\n"], { type: "application/json" }),
      now,
    );
    workspace.write(
      root,
      "coverage/lcov.info",
      new Blob([
        "TN:\nSF:src/checkout/total.ts\nLF:38\nLH:35\nend_of_record\n",
      ]),
      now,
    );
  }
}

// run plays a script as the turn. answers, by request ID, are approvals that
// a person has already given, which the turn does not wait for. asks is set
// for a harness that asks a person before the calls that the script marks.
function run(turn, play, { answers = {}, instant = false, asks = false } = {}) {
  const session = db.sessions.find((other) => other.id === turn.session_id);
  const agent = db.agents.find((other) => other.id === session.agent_id);
  const harness = agent.harness === "codex" ? "codex" : "opencode";
  // Codex does not support SSE MCP servers, and the runner leaves them out.
  const given = serversOf.get(turn.id) || [];
  const supported = (server) =>
    harness !== "codex" || server.transport !== "sse";
  const servers = given.filter(supported);
  const unsupported = given.filter((server) => !supported(server));
  const state = {
    cancelled: false,
    instant,
    wake: null,
    asked: 0,
    written: 0,
    stop: "end_turn",
  };
  runs.set(turn.id, state);

  const check = () => {
    if (state.cancelled) throw new Cancelled();
  };
  const pause = (ms) => {
    check();
    if (state.instant || mock.speed === 0) return Promise.resolve().then(check);
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        state.wake = null;
        resolve();
      }, ms * mock.speed);
      state.wake = () => {
        clearTimeout(timer);
        reject(new Cancelled());
      };
    });
  };
  const send = (type, data) => {
    check();
    emit(turn.id, type, data);
  };

  // write streams text as deltas, a few characters at a time.
  const write = async (type, words) => {
    if (state.instant || mock.speed === 0) {
      send(type, { text: words });
      return;
    }
    const pieces = words.match(/\s*\S{1,6}|\s+/g) || [];
    for (let i = 0; i < pieces.length; i += 2) {
      send(type, { text: pieces.slice(i, i + 2).join("") });
      await pause(26);
    }
  };

  // ask sends an approval request and waits for its answer.
  const ask = async (call) => {
    const id = String(++state.asked);
    const request = { id, tool_call: call, options: OPTIONS[harness](call) };
    const asked = { request, answered: false, resolved: false };
    if (!approvalsOf.has(turn.id)) approvalsOf.set(turn.id, new Map());
    approvalsOf.get(turn.id).set(id, asked);
    send("approval.requested", request);
    if (answers[id]) {
      Object.assign(asked, {
        answered: true,
        optionID: answers[id].option,
        by: answers[id].by,
      });
    } else {
      state.instant = false;
      await new Promise((resolve, reject) => {
        asked.settle = resolve;
        state.wake = () => reject(new Cancelled());
      });
      state.wake = null;
      await pause(180);
    }
    asked.resolved = true;
    const resolved = { id, outcome: "selected", option_id: asked.optionID };
    if (asked.by) resolved.answered_by = asked.by;
    send("approval.resolved", resolved);
    return request.options.find((option) => option.id === asked.optionID);
  };

  // needsApproval reports whether the harness asks before this tool call. It
  // does not ask again after "always".
  const needsApproval = (spec) =>
    asks && spec.asks && !(session.allowed || []).includes(spec.kind);
  const approve = async (spec, call) => {
    if (!needsApproval(spec)) return true;
    const chosen = await ask(call);
    if (chosen.kind === "allow_always")
      session.allowed = [...(session.allowed || []), spec.kind];
    return chosen.kind.startsWith("allow");
  };

  const opencodeTool = async (spec) => {
    const id = callID();
    const name =
      { execute: "bash", read: "read", edit: "edit", search: "grep" }[
        spec.kind
      ] || spec.kind;
    const title = spec.command || relative(spec.path);
    const input = spec.command
      ? { command: spec.command, cwd: "/home/workspace" }
      : spec.kind === "edit"
        ? { filePath: spec.path, oldString: spec.before, newString: spec.after }
        : { filePath: spec.path };
    send("tool.call", {
      id,
      title: name,
      kind: spec.kind,
      status: "pending",
      input: {},
    });
    await pause(120);
    send("tool.update", {
      id,
      title,
      kind: spec.kind,
      status: "pending",
      input,
    });
    if (
      !(await approve(spec, {
        id,
        title,
        kind: spec.kind,
        status: "pending",
        input,
      }))
    ) {
      send("tool.update", {
        id,
        status: "failed",
        output: {
          error: "The user rejected permission to use this specific tool call.",
        },
      });
      return false;
    }
    send("tool.update", {
      id,
      title,
      kind: spec.kind,
      status: "in_progress",
      input,
    });
    await pause(spec.takes || 600);
    const output =
      spec.kind === "edit"
        ? {
            output: "Edit applied successfully.",
            metadata: { diff: spec.diff },
          }
        : spec.command
          ? {
              output: spec.output,
              metadata: { output: spec.output, exit: 0, truncated: false },
            }
          : { output: spec.output, metadata: { truncated: false } };
    send("tool.update", { id, status: "completed", title, output });
    return true;
  };

  // Codex runs commands in a terminal of its own, and reports their output
  // only in the meta of the events: its tool calls end with an exit code.
  const codexTool = async (spec) => {
    const id = callID();
    const command =
      spec.command ||
      (spec.kind === "read" ? `sed -n 1,200p ${relative(spec.path)}` : null);
    if (spec.kind === "edit") {
      const title = "Edit " + base(spec.path);
      send("tool.call", {
        id,
        title,
        kind: "edit",
        status: "in_progress",
        input: {
          changes: { [spec.path]: { type: "update", unified_diff: spec.diff } },
        },
      });
      await pause(spec.takes || 600);
      send("tool.update", { id, status: "completed" });
      return true;
    }
    const kind = spec.reads ? "read" : spec.kind;
    const title =
      spec.summary ||
      (spec.kind === "read" ? "Read " + base(spec.path) : command);
    const input = { command, cwd: "/home/workspace" };
    if (!(await approve(spec, { id, title, kind, status: "pending", input }))) {
      send("tool.call", {
        id,
        title,
        kind,
        status: "failed",
        input,
        meta: {
          terminal_exit: { exit_code: null, signal: null, terminal_id: id },
        },
      });
      return false;
    }
    send("tool.call", {
      id,
      title,
      kind,
      status: "in_progress",
      input,
      meta: { terminal_info: { cwd: "/home/workspace", terminal_id: id } },
    });
    await pause(spec.takes || 600);
    send("tool.update", {
      id,
      status: "completed",
      output: { exit_code: 0 },
      meta: {
        terminal_output_delta: { data: spec.output || "", terminal_id: id },
      },
    });
    send("tool.update", {
      id,
      meta: { terminal_exit: { exit_code: 0, signal: null, terminal_id: id } },
    });
    return true;
  };

  // A call to an MCP server's tool, with the title and kind that each
  // harness gives it. The runner adds the server and the tool, from the
  // servers that it gave the harness.
  const mcpTool = async (server, tool, { input, output, asks }) => {
    const id = callID();
    const call = {
      id,
      title:
        harness === "codex"
          ? `mcp.${server.slug}.${tool}`
          : `${server.slug}_${tool}`,
      kind: harness === "codex" ? "execute" : "other",
      status: "pending",
      input,
      mcp: { server: server.id, slug: server.slug, tool },
    };
    send("tool.call", call);
    if (!(await approve({ asks, kind: "mcp:" + server.slug }, call))) {
      send("tool.update", {
        id,
        status: "failed",
        output: {
          error: "The user rejected permission to use this specific tool call.",
        },
      });
      return false;
    }
    send("tool.update", { id, status: "in_progress" });
    await pause(700);
    send("tool.update", { id, status: "completed", output: { output } });
    return true;
  };

  const context = {
    turn,
    session,
    agent,
    harness,
    // The MCP servers that the turn has, with their tools.
    servers,
    mcp: mcpTool,
    pause,
    emit: send,
    think: (words) => write("thought.delta", words),
    say: async (words) => {
      state.written += words.length;
      await write("message.delta", words);
    },
    plan: async (entries) => {
      send("plan.update", {
        entries: entries.map(([content, status]) => ({
          content,
          priority: "medium",
          status,
        })),
      });
      await pause(200);
    },
    // draw sends a surface's messages as an agent streams them, gap ms
    // apart.
    draw: async (id, messages, gap = 160) => {
      for (const [index, message] of messages.entries()) {
        if (index) await pause(gap);
        send("surface.update", { id, message });
      }
    },
    // ask waits for a person to answer on a surface, and returns the
    // answer: what they said or the button that they pressed, with the
    // surface's data if they changed it. Its request is numbered together
    // with the approval requests.
    ask: async (id) => {
      const asked = { id, request: String(++state.asked), answer: null };
      if (!surfacesOf.has(turn.id)) surfacesOf.set(turn.id, new Map());
      surfacesOf.get(turn.id).set(id, asked);
      send("surface.waiting", { id, request: asked.request });
      state.instant = false;
      await new Promise((resolve, reject) => {
        asked.settle = resolve;
        state.wake = () => reject(new Cancelled());
      });
      state.wake = null;
      send("surface.answered", {
        id,
        request: asked.request,
        ...asked.answer,
      });
      await pause(160);
      return asked.answer;
    },
    tool: async (spec) => {
      const done = await (harness === "codex"
        ? codexTool(spec)
        : opencodeTool(spec));
      // Apply what the call did to the workspace files.
      if (done) await did(session, agent, spec);
      return done;
    },
    // hang starts a tool call and leaves it unfinished.
    hang: (spec) => {
      const title = spec.command || relative(spec.path);
      send("tool.call", {
        id: callID(),
        title,
        kind: spec.kind,
        status: "in_progress",
        input: spec.command
          ? { command: spec.command }
          : { filePath: spec.path },
      });
    },
    // refused ends the turn after a person refused an action. Both harnesses
    // end the turn, Codex with the stop reason "cancelled".
    refused: () => {
      state.stop = harness === "codex" ? "cancelled" : "end_turn";
    },
    fail: (reason, message, endsSession) => {
      throw new Failed(reason, message, endsSession);
    },
  };

  const usage = () => {
    const input = 5200 + turn.seq * 2600 + Math.floor(Math.random() * 900);
    const output = 40 + Math.ceil(state.written / 3.6);
    const reported = {
      total_tokens: input + output,
      input_tokens: input,
      output_tokens: output,
    };
    return harness === "codex"
      ? {
          ...reported,
          thought_tokens: 0,
          cached_read_tokens: Math.floor(input * 0.6),
          cached_write_tokens: 0,
        }
      : reported;
  };

  (async () => {
    try {
      if (!turn.started_at && !play.never) {
        // A turn waits for a sandbox to be created if its session has none
        // or lost it, and for a sleeping one to wake. The session reports
        // its sandbox awake from the moment that it is created or woken.
        const wait =
          !session.sandbox || session.sandbox === "lost"
            ? 1900
            : session.sandbox === "asleep"
              ? 1500
              : 350;
        session.sandbox = "awake";
        changed();
        await pause(wait);
        turn.started_at = iso();
        send("turn.started", {});
        if (unsupported.length)
          send("mcp.unsupported", {
            servers: unsupported.map(({ id, slug, transport }) => ({
              id,
              name: slug,
              transport,
            })),
          });
        await pause(300);
      }
      await play(context);
      check();
      end(turn, "completed", { stop_reason: state.stop, usage: usage() });
    } catch (error) {
      if (error instanceof Cancelled) {
        end(
          turn,
          "cancelled",
          turn.started_at ? { stop_reason: "cancelled" } : {},
        );
      } else if (error instanceof Failed) {
        // A turn that timed out leaves its sandbox asleep, and a session
        // whose sandbox is gone reports it lost. An expired session has
        // ended.
        if (error.failure.reason === "timed_out") session.sandbox = "asleep";
        if (error.failure.reason === "sandbox_lost") session.sandbox = "lost";
        if (error.endsSession) {
          Object.assign(session, { ended_at: iso(), end_reason: "expired" });
          delete session.sandbox;
        }
        end(turn, "failed", { failure: error.failure });
      } else {
        console.error("mock: script failed", error);
        end(turn, "failed", {
          failure: { reason: "runner_error", message: String(error) },
        });
      }
    }
  })();
}

// lull puts to sleep the sandboxes of sessions that have been idle for a
// while, as the Supervisor does.
function lull() {
  for (const session of db.sessions) {
    if (session.sandbox !== "awake") continue;
    const turns = db.turns.filter((turn) => turn.session_id === session.id);
    if (turns.some((turn) => !turn.ended_at)) continue;
    // Reading and writing its files also counts as use.
    const last = Math.max(
      used.get(session.id) ?? 0,
      ...turns.map((turn) => Date.parse(turn.ended_at)),
    );
    if (Date.now() - last >= IDLE * mock.speed) session.sandbox = "asleep";
  }
  changed();
}

// cancel stops a turn. Its approval requests that still wait for an answer
// end as cancelled, and so does a call that waits on a surface.
function cancel(turn) {
  const state = runs.get(turn.id);
  for (const asked of approvalsOf.get(turn.id)?.values() || []) {
    if (!asked.resolved) {
      asked.resolved = true;
      emit(turn.id, "approval.resolved", {
        id: asked.request.id,
        outcome: "cancelled",
      });
    }
  }
  for (const asked of surfacesOf.get(turn.id)?.values() || []) {
    if (!asked.answer) {
      emit(turn.id, "surface.cancelled", {
        id: asked.id,
        request: asked.request,
      });
    }
  }
  if (!state) return;
  state.cancelled = true;
  state.wake?.();
}

// chosen returns the scenario that the mock is set to, and sets it back to
// "auto".
function chosen() {
  const scenario = mock.scenario;
  mock.scenario = "auto";
  return scenario;
}

// accept makes a message, with the files uploaded for it, the session's next
// turn, and starts it as the scenario says.
function accept(session, who, words, scenario, files = [], action) {
  if (session.ended_at) refuse(409, "session_ended", "the session has ended");
  const turns = db.turns.filter((turn) => turn.session_id === session.id);
  if (turns.some((turn) => !turn.ended_at))
    refuse(409, "session_busy", "the session has an unfinished turn");
  // A message carries only files of its session that no message carries
  // yet.
  const attached = files.map((id) =>
    db.attachments.find(
      (attachment) =>
        attachment.id === id &&
        attachment.session_id === session.id &&
        !attachment.turn_id,
    ),
  );
  if (attached.includes(undefined) || new Set(files).size !== files.length)
    refuse(
      400,
      "unknown_attachment",
      "an attachment is not one of the session that no message carries yet",
    );
  if (scenario === "queue_full")
    refuse(429, "queue_full", "too many turns are queued; retry later", {
      "Retry-After": "5",
    });
  const turn = {
    id: uuid7(),
    session_id: session.id,
    seq: turns.length + 1,
    state: "queued",
    text: words,
    created_by: who.id,
    created_at: iso(),
  };
  if (action) turn.action = action;
  db.turns.push(turn);
  db.items.set(turn.id, []);
  const names = uniqueNames(attached.map((attachment) => attachment.name));
  attached.forEach((attachment, position) =>
    Object.assign(attachment, {
      turn_id: turn.id,
      position,
      name: names[position],
    }),
  );
  const play = script(scenario, words, turn.action);
  const dispatch = () => {
    turn.state = "running";
    // The turn has the MCP servers that its session has when it begins.
    serversOf.set(
      turn.id,
      mcpOf(session).map((id) =>
        db.mcpServers.find((other) => other.id === id),
      ),
    );
    changed();
    run(turn, play, { asks: scenario === "approval" });
  };

  if (scenario !== "queue" && scenario !== "expire") {
    queueMicrotask(dispatch);
    return turn;
  }
  // The turn waits in the queue behind two others.
  const waiting = { cancelled: false, wake: null };
  runs.set(turn.id, waiting);
  const wait = (ms) =>
    new Promise((resolve, reject) => {
      if (waiting.cancelled) {
        reject(new Cancelled());
        return;
      }
      const timer = setTimeout(resolve, ms * (mock.speed || 0.02));
      waiting.wake = () => {
        clearTimeout(timer);
        reject(new Cancelled());
      };
    });
  (async () => {
    try {
      emit(turn.id, "turn.queued", { position: 3 });
      await wait(2200);
      emit(turn.id, "turn.queued", { position: 2 });
      await wait(2600);
      if (scenario === "expire") {
        await wait(3200);
        end(turn, "expired");
        return;
      }
      emit(turn.id, "turn.queued", { position: 1 });
      await wait(2200);
      runs.delete(turn.id);
      dispatch();
    } catch (error) {
      if (!(error instanceof Cancelled)) throw error;
    }
  })();
  return turn;
}

// ---- Routes ---------------------------------------------------------------

const routes = [];
const route = (method, path, handler) => {
  const pattern = new RegExp("^" + path.replace(/\{\w+\}/g, "([^/]+)") + "$");
  routes.push({ method, path, pattern, handler });
};

route("GET", "/v1/me", ({ who }) => {
  const me = { admin: who.admin };
  if (who.id)
    Object.assign(me, {
      id: who.id,
      subject: who.subject,
      username: who.username,
      display_name: who.display_name,
    });
  if (who.groups.length) me.groups = who.groups;
  return [200, me];
});

route("GET", "/v1/roles", () => [200, { roles: db.roles }]);
route("PUT", "/v1/roles/{name}", ({ who, body }, name) => {
  administrator(who);
  const request = decode(body, ["permissions"]);
  if (request.permissions == null) invalid("permissions is required");
  const set = granted(request.permissions);
  const role = db.roles.find((other) => other.name === name);
  if (!role) notFound();
  Object.assign(role, { permissions: set, updated_at: iso() });
  if (who.id) role.updated_by = who.id;
  return [200, role];
});

route("POST", "/v1/projects", ({ who, body }) => {
  administrator(who);
  const request = decode(body, ["slug", "name"]);
  checkSlug(text(request.slug));
  if (db.projects.some((project) => project.slug === request.slug))
    refuse(409, "slug_taken", "the slug is already taken");
  const project = {
    id: uuid7(),
    slug: request.slug,
    name: text(request.name),
    created_at: iso(),
  };
  db.projects.push(project);
  return [201, project];
});
route("GET", "/v1/projects", ({ who }) => {
  const projects = who.admin
    ? db.projects
    : db.projects.filter((project) => permissionsOf(project.id, who).length);
  return [
    200,
    {
      projects: [...projects].sort((a, b) =>
        a.created_at.localeCompare(b.created_at),
      ),
    },
  ];
});
route("GET", "/v1/projects/{pid}", ({ who }, pid) => {
  const project = inProject(who, pid, "project.view");
  return [200, project];
});

// inProject returns the project if the caller has the permission in it.
function inProject(who, pid, permission) {
  if (!UUID.test(pid)) notFound();
  may(who, pid, permission);
  return one(db.projects, pid);
}

route("GET", "/v1/projects/{pid}/members", ({ who }, pid) => {
  inProject(who, pid, "project.view");
  return [
    200,
    {
      members: db.members
        .filter((member) => member.project_id === pid)
        .map(memberRecord),
    },
  ];
});

// grant reads the role, or the permissions, that a request gives a member.
function grant(request) {
  const role = text(request.role);
  if (!role || role === "custom") {
    if (request.permissions == null)
      invalid("a member needs a role or its own permissions");
    return { permissions: granted(request.permissions) };
  }
  if (request.permissions != null)
    invalid("a member with a role cannot have its own permissions");
  const names = db.roles.map((other) => other.name);
  if (!names.includes(role))
    invalid(`unknown role "${role}"; the roles are ${names.join(", ")}`);
  return { role };
}

route("POST", "/v1/projects/{pid}/members", ({ who, body }, pid) => {
  administrator(who);
  one(db.projects, pid);
  const request = decode(body, ["user", "group", "role", "permissions"]);
  const username = text(request.user),
    group = text(request.group);
  if (!username === !group)
    invalid("exactly one of user and group is required");
  const given = grant(request);
  const member = {
    id: uuid7(),
    project_id: pid,
    ...given,
    created_at: iso(),
    updated_at: iso(),
  };
  if (who.id) member.updated_by = who.id;
  const mine = db.members.filter((other) => other.project_id === pid);
  if (group) {
    if (mine.some((other) => other.group === group))
      refuse(409, "member_exists", "the project already has this member");
    member.group = group;
  } else {
    const user = db.users.find((other) => other.username === username);
    const same = (other) =>
      other.user &&
      (user ? other.user.id === user.id : other.user.username === username);
    if (mine.some(same))
      refuse(409, "member_exists", "the project already has this member");
    member.user = user ? { id: user.id } : { username };
  }
  db.members.push(member);
  return [201, memberRecord(member)];
});
route("PUT", "/v1/members/{mid}", ({ who, body }, mid) => {
  administrator(who);
  const given = grant(decode(body, ["role", "permissions"]));
  const member = one(db.members, mid);
  delete member.role;
  delete member.permissions;
  Object.assign(member, given, { updated_at: iso() });
  if (who.id) member.updated_by = who.id;
  return [200, memberRecord(member)];
});
route("DELETE", "/v1/members/{mid}", ({ who }, mid) => {
  administrator(who);
  const member = one(db.members, mid);
  db.members.splice(db.members.indexOf(member), 1);
  return [204, null];
});

route("POST", "/v1/projects/{pid}/secret-stores", ({ who, body }, pid) => {
  inProject(who, pid, "connections.manage");
  const store = {
    id: uuid7(),
    project_id: pid,
    ...readStore(body),
    created_at: iso(),
    updated_at: iso(),
  };
  db.stores.push(store);
  return [201, storeRecord(store)];
});
route("GET", "/v1/secret-stores/{id}", ({ who }, id) => {
  const store = one(db.stores, id);
  may(who, store.project_id, "project.view");
  return [200, storeRecord(store)];
});
route("PUT", "/v1/secret-stores/{id}", ({ who, body }, id) => {
  const store = one(db.stores, id);
  may(who, store.project_id, "connections.manage");
  Object.assign(store, readStore(body), { updated_at: iso() });
  return [200, storeRecord(store)];
});

route("POST", "/v1/projects/{pid}/providers", ({ who, body }, pid) => {
  inProject(who, pid, "connections.manage");
  const provider = {
    id: uuid7(),
    project_id: pid,
    ...readProvider(body, pid),
    created_at: iso(),
    updated_at: iso(),
  };
  db.providers.push(provider);
  return [201, providerRecord(provider)];
});
// The models that the example endpoints list, by host. Any other host lists
// two models of its own.
const MODELS = {
  "llm.example.com": ["coder-large", "coder-small", "reasoner-mini"],
  "vllm.models.svc.cluster.local": ["qwen-coder-32b"],
};

// modelsAt asks the endpoint at address for its models, with the headers and
// the key. The mock endpoints answer by the request: a host under ".invalid"
// is not reached, a key that begins with "wrong" is rejected, a host that
// begins with "routed." answers 400 without the header x-gateway-route, a
// URL that ends in "/none" has no models, and localhost answers without a
// list.
function modelsAt(address, key, headers = []) {
  const at = new URL(address);
  if (at.hostname.endsWith(".invalid"))
    return {
      reached: false,
      reason: "the endpoint cannot be reached",
      duration_ms: 5003,
    };
  const listed = { reached: true, status: 200, duration_ms: 120 };
  if (text(key?.value).startsWith("wrong")) listed.status = 401;
  else if (
    at.hostname.startsWith("routed.") &&
    !headers.some((header) => header.name === "x-gateway-route")
  )
    listed.status = 400;
  else if (at.pathname.replace(/\/$/, "").endsWith("/none"))
    listed.status = 404;
  else if (at.hostname !== "localhost")
    listed.models = MODELS[at.hostname] ?? ["model-a", "model-b"];
  return listed;
}

// Lists an endpoint's models without storing the provider. The provider that
// the request names, if any, lends its stored secrets.
route("POST", "/v1/projects/{pid}/providers/models", ({ who, body }, pid) => {
  inProject(who, pid, "connections.manage");
  const request = decode(body, ["url", "headers", "api_key", "provider"]);
  const existing =
    request.provider &&
    db.providers.find(
      (other) => other.id === request.provider && other.project_id === pid,
    );
  const { headers } = providerAt(request, pid, existing || undefined);
  return [200, modelsAt(request.url, request.api_key, headers)];
});
route("GET", "/v1/providers/{id}/models", ({ who }, id) => {
  const provider = one(db.providers, id);
  may(who, provider.project_id, "agents.manage");
  return [200, modelsAt(provider.url, undefined, provider.headers)];
});
route("GET", "/v1/providers/{id}", ({ who }, id) => {
  const provider = one(db.providers, id);
  may(who, provider.project_id, "project.view");
  return [200, providerRecord(provider)];
});
route("PUT", "/v1/providers/{id}", ({ who, body }, id) => {
  const provider = one(db.providers, id);
  may(who, provider.project_id, "connections.manage");
  const read = readProvider(body, provider.project_id, provider);
  // The name, URL, headers and key are replaced together: a provider given
  // no headers or no key has none afterward.
  delete provider.api_key_sealed;
  delete provider.api_key_at;
  Object.assign(provider, read, { updated_at: iso() });
  return [200, providerRecord(provider)];
});

route("GET", "/v1/projects/{pid}/mcp-servers", ({ who }, pid) => {
  inProject(who, pid, "project.view");
  return [
    200,
    {
      mcp_servers: db.mcpServers
        .filter((server) => server.project_id === pid)
        .map(mcpServerRecord),
    },
  ];
});
// A server is asked for its tools when it is saved, and keeps the tools that
// it lists.
route("POST", "/v1/projects/{pid}/mcp-servers", ({ who, body }, pid) => {
  inProject(who, pid, "connections.manage");
  const request = decode(body, ["slug", "name", "url", "transport", "headers"]);
  checkSlug(text(request.slug));
  const read = mcpServerAt(request, pid);
  if (
    db.mcpServers.some(
      (server) => server.project_id === pid && server.slug === request.slug,
    )
  )
    refuse(409, "slug_taken", "the slug is already taken");
  const listed = toolsAt(read.url, read.transport, read.headers);
  const server = {
    id: uuid7(),
    project_id: pid,
    slug: request.slug,
    ...read,
    created_at: iso(),
    updated_at: iso(),
  };
  if (listed.tools) {
    server.tools = listed.tools;
    server.tools_listed_at = server.created_at;
  }
  db.mcpServers.push(server);
  return [201, mcpServerRecord(server)];
});
// Lists a server's tools without storing the server. The server that the
// request names, if any, lends its stored secrets.
route("POST", "/v1/projects/{pid}/mcp-servers/tools", ({ who, body }, pid) => {
  inProject(who, pid, "connections.manage");
  const request = decode(body, ["url", "transport", "headers", "server"]);
  const existing =
    request.server &&
    db.mcpServers.find(
      (other) => other.id === request.server && other.project_id === pid,
    );
  if (request.server && !existing)
    invalid("server must be the ID of an MCP server of the project");
  const read = mcpServerAt(request, pid, existing || undefined);
  return [200, toolsAt(read.url, read.transport, read.headers)];
});
route("GET", "/v1/mcp-servers/{id}", ({ who }, id) => {
  const server = one(db.mcpServers, id);
  may(who, server.project_id, "project.view");
  return [200, mcpServerRecord(server)];
});
route("PUT", "/v1/mcp-servers/{id}", ({ who, body }, id) => {
  const server = one(db.mcpServers, id);
  may(who, server.project_id, "connections.manage");
  const request = decode(body, ["slug", "name", "url", "transport", "headers"]);
  if (text(request.slug) && request.slug !== server.slug)
    invalid("slug cannot be changed");
  const read = mcpServerAt(request, server.project_id, server);
  const listed = toolsAt(read.url, read.transport, read.headers);
  // The rest is replaced together, with the tools that the server lists
  // now, if it answered.
  Object.assign(server, read, { updated_at: iso() });
  if (listed.tools) {
    server.tools = listed.tools;
    server.tools_listed_at = server.updated_at;
  }
  return [200, mcpServerRecord(server)];
});
// Deleting a server removes it from the agents whose sessions start with it,
// and from the sessions that turned it on or off.
route("DELETE", "/v1/mcp-servers/{id}", ({ who }, id) => {
  const server = one(db.mcpServers, id);
  may(who, server.project_id, "connections.manage");
  db.mcpServers = db.mcpServers.filter((other) => other.id !== id);
  for (const agent of db.agents) {
    if (agent.mcp_servers?.includes(id))
      agent.mcp_servers = agent.mcp_servers.filter((other) => other !== id);
  }
  for (const session of db.sessions) {
    if (session.mcp && id in session.mcp) delete session.mcp[id];
  }
  return [204, null];
});
// Asks a server for its tools again, with its stored secrets, and keeps them
// if it answers.
route("POST", "/v1/mcp-servers/{id}/tools", ({ who }, id) => {
  const server = one(db.mcpServers, id);
  may(who, server.project_id, "connections.manage");
  const listed = toolsAt(server.url, server.transport, server.headers);
  if (listed.tools) {
    server.tools = listed.tools;
    server.tools_listed_at = iso();
  }
  return [200, listed];
});

// agentSettings checks what a request sets on a project agent, besides its
// slug and harness, and returns it.
function agentSettings(request, pid) {
  if (request.model == null) invalid("model is required");
  decode(request.model, ["provider", "name"]);
  const provider =
    UUID.test(request.model.provider) &&
    db.providers.find(
      (other) =>
        other.id === request.model.provider && other.project_id === pid,
    );
  if (!provider)
    invalid("model.provider must be the ID of a provider of the project");
  if (!text(request.model.name)) invalid("model.name is required");
  const settings = {
    name: text(request.name),
    description: text(request.description),
  };
  if (text(request.instructions)) settings.instructions = request.instructions;
  settings.model = { provider: provider.id, name: request.model.name };
  const servers = mcpServersOf(request.mcp_servers, pid, "mcp_servers");
  if (servers.length) settings.mcp_servers = servers;
  return settings;
}

// mcpServersOf checks a list of the project's MCP server IDs, named by its
// place in the body.
function mcpServersOf(given, pid, where) {
  if (given == null) return [];
  if (!Array.isArray(given))
    invalid("request body is not valid JSON for this endpoint");
  given.forEach((id, index) => {
    const known = db.mcpServers.some(
      (server) => server.id === id && server.project_id === pid,
    );
    if (!known)
      invalid(
        `${where}[${index}] must be the ID of an MCP server of the project`,
      );
  });
  return [...new Set(given)];
}

const AGENT = [
  "slug",
  "name",
  "description",
  "harness",
  "instructions",
  "model",
  "mcp_servers",
];

route("POST", "/v1/projects/{pid}/agents", ({ who, body }, pid) => {
  inProject(who, pid, "agents.manage");
  const request = decode(body, AGENT);
  checkSlug(text(request.slug));
  if (!db.config.harnesses.includes(request.harness))
    invalid("harness must be one of the configured harnesses");
  const settings = agentSettings(request, pid);
  // A deleted agent does not hold its slug.
  if (
    db.agents.some(
      (agent) =>
        agent.project_id === pid &&
        agent.slug === request.slug &&
        !agent.deleted_at,
    )
  )
    refuse(409, "slug_taken", "the slug is already taken");
  const now = iso();
  const agent = {
    id: uuid7(),
    project_id: pid,
    slug: request.slug,
    harness: request.harness,
    created_at: now,
    updated_at: now,
    ...settings,
  };
  db.agents.push(agent);
  return [201, agent];
});
route("PUT", "/v1/agents/{aid}", ({ who, body }, aid) => {
  const agent = one(db.agents, aid);
  may(who, agent.project_id, "agents.manage");
  const request = decode(body, AGENT);
  // The slug and harness do not change: the body leaves them out or repeats
  // them.
  if (text(request.slug) && request.slug !== agent.slug)
    invalid("slug cannot be changed");
  if (text(request.harness) && request.harness !== agent.harness)
    invalid("harness cannot be changed");
  const settings = agentSettings(request, agent.project_id);
  if (agent.deleted_at) refuse(409, "agent_deleted", "the agent is deleted");
  // The rest is replaced together: what the body leaves out is empty
  // afterward.
  delete agent.instructions;
  delete agent.mcp_servers;
  Object.assign(agent, settings, { updated_at: iso() });
  return [200, agent];
});
route("DELETE", "/v1/agents/{aid}", ({ who }, aid) => {
  const agent = one(db.agents, aid);
  // Every member's sessions end, so this also takes the permission to end
  // them.
  may(who, agent.project_id, "agents.manage");
  may(who, agent.project_id, "sessions.control_all");
  if (agent.deleted_at) return [200, agent];
  const live = db.sessions.filter(
    (session) => session.agent_id === aid && !session.ended_at,
  );
  if (
    db.turns.some(
      (turn) =>
        !turn.ended_at &&
        live.some((session) => session.id === turn.session_id),
    )
  ) {
    refuse(409, "session_busy", "the session has an unfinished turn");
  }
  // Its sessions end as if a caller ended them, with the reason. The agent
  // is kept, but no longer listed.
  const now = iso();
  for (const session of live) {
    Object.assign(session, { ended_at: now, end_reason: "agent_deleted" });
    delete session.sandbox;
  }
  agent.deleted_at = now;
  return [200, agent];
});
route("GET", "/v1/projects/{pid}/agents", ({ who }, pid) => {
  inProject(who, pid, "project.view");
  return [
    200,
    {
      agents: db.agents.filter(
        (agent) => agent.project_id === pid && !agent.deleted_at,
      ),
    },
  ];
});
route("GET", "/v1/agents/{aid}", ({ who }, aid) => {
  const agent = one(db.agents, aid);
  may(who, agent.project_id, "project.view");
  return [200, agent];
});

route("POST", "/v1/agents/{aid}/sessions", ({ who, body }, aid) => {
  const agent = one(db.agents, aid);
  may(who, agent.project_id, "sessions.run");
  const request = decode(body, ["title", "mcp_servers"], true);
  if (agent.deleted_at) refuse(409, "agent_deleted", "the agent is deleted");
  const session = {
    id: uuid7(),
    agent_id: aid,
    title: text(request.title),
    created_at: iso(),
  };
  if (who.id) session.created_by = who.id;
  // A session given its MCP servers stores how they differ from its
  // agent's, so that it follows the agent for the others.
  if (request.mcp_servers != null) {
    const on = mcpServersOf(
      request.mcp_servers,
      agent.project_id,
      "mcp_servers",
    );
    const of = agent.mcp_servers || [];
    session.mcp = {};
    for (const server of db.mcpServers) {
      if (server.project_id !== agent.project_id) continue;
      if (on.includes(server.id) !== of.includes(server.id))
        session.mcp[server.id] = on.includes(server.id);
    }
  }
  db.sessions.push(session);
  return [201, sessionRecord(session)];
});
// The sessions that the caller may read: their own with sessions.run, and
// everyone's with sessions.view_all or as an administrator. With mine, only
// their own.
route("GET", "/v1/agents/{aid}/sessions", ({ who, query }, aid) => {
  if (!UUID.test(aid)) notFound();
  const limit = page(query, "limit", 20, 100);
  const before = query.get("before") || "ffffffff-ffff-ffff-ffff-ffffffffffff";
  if (!UUID.test(before)) invalid("before must be an ID");
  const mine = query.get("mine") || "false";
  if (mine !== "true" && mine !== "false") {
    invalid("mine must be true or false");
  }
  const agent = one(db.agents, aid);
  let by = mine === "true" ? who.id : null,
    readable = true;
  if (!who.admin) {
    const permissions = held(who, agent.project_id);
    if (!permissions.includes("sessions.view_all")) {
      by = who.id;
      readable = permissions.includes("sessions.run");
    }
  }
  const sessions = !readable
    ? []
    : db.sessions
        .filter(
          (session) =>
            session.agent_id === aid &&
            (!by || session.created_by === by) &&
            session.id < before,
        )
        .sort((a, b) => (a.id < b.id ? 1 : -1))
        .slice(0, limit)
        .map(sessionRecord);
  return [200, { sessions }];
});

// withSession returns the session if the caller may do the act on it.
function withSession(who, sid, act) {
  const session = one(db.sessions, sid);
  mayWith(who, session, null, act);
  return session;
}
function withTurn(who, tid, act) {
  const turn = one(db.turns, tid);
  mayWith(who, one(db.sessions, turn.session_id), turn.created_by, act);
  return turn;
}

route("GET", "/v1/sessions/{sid}", ({ who }, sid) => [
  200,
  sessionRecord(withSession(who, sid, "reads")),
]);
route("PATCH", "/v1/sessions/{sid}", ({ who, body }, sid) => {
  const session = withSession(who, sid, "retitles");
  const request = decode(body, ["title"]);
  if (request.title == null) invalid("title is required");
  session.title = text(request.title);
  return [200, sessionRecord(session)];
});
route("DELETE", "/v1/sessions/{sid}", ({ who }, sid) => {
  const session = withSession(who, sid, "ends");
  if (db.turns.some((turn) => turn.session_id === sid && !turn.ended_at))
    refuse(409, "session_busy", "the session has an unfinished turn");
  if (!session.ended_at) session.ended_at = iso();
  // The sandbox is deleted with the session.
  delete session.sandbox;
  return [200, sessionRecord(session)];
});
// Turns one of the project's MCP servers on or off for a session's next
// turns, for whoever may send the session messages. A server set as the
// agent has it follows the agent from then on.
route(
  "PUT",
  "/v1/sessions/{sid}/mcp-servers/{msid}",
  ({ who, body }, sid, msid) => {
    const session = withSession(who, sid, "sends");
    const request = decode(body, ["enabled"]);
    if (typeof request.enabled !== "boolean")
      invalid("enabled must be true or false");
    const agent = one(db.agents, session.agent_id);
    const server = db.mcpServers.find(
      (other) => other.id === msid && other.project_id === agent.project_id,
    );
    if (!server) notFound();
    if (session.ended_at) refuse(409, "session_ended", "the session has ended");
    session.mcp = { ...session.mcp };
    if ((agent.mcp_servers || []).includes(msid) === request.enabled)
      delete session.mcp[msid];
    else session.mcp[msid] = request.enabled;
    return [200, sessionRecord(session)];
  },
);
// Resets a session to its agent's MCP servers.
route("DELETE", "/v1/sessions/{sid}/mcp-servers", ({ who }, sid) => {
  const session = withSession(who, sid, "sends");
  if (session.ended_at) refuse(409, "session_ended", "the session has ended");
  delete session.mcp;
  return [200, sessionRecord(session)];
});
// The installation's limits on attachments and on files uploaded to a
// workspace.
route("GET", "/v1/limits", () => {
  const { maxAttachmentBytes, maxAttachments, maxFileBytes } = db.config;
  return [
    200,
    {
      max_attachment_bytes: maxAttachments ? maxAttachmentBytes : 0,
      max_attachments: maxAttachments,
      max_file_bytes: maxFileBytes,
    },
  ];
});

// ---- The files of a workspace -----------------------------------------------

// The default numbers of entries in a directory listing and in a search.
const LISTED = 200;
const FOUND = 100;

// How long a sandbox takes to wake up, and to be created, in ms.
const WAKES = 900;
const BEGINS = 1600;

// filesOf returns the session's workspace for a caller who may do the act,
// and how long the response waits for the sandbox. A sleeping sandbox is
// woken if a worker has room for it. A session without a sandbox has an
// empty workspace; writing to it creates the sandbox. An ended session has
// no files.
function filesOf(who, sid, act) {
  const session = withSession(who, sid, act);
  if (session.ended_at) refuse(409, "session_ended", "the session has ended");
  let wait = 0;
  if (session.sandbox !== "awake") {
    const none = !session.sandbox || session.sandbox === "lost";
    if (!none || act !== "reads") {
      if (!mock.room)
        refuse(
          503,
          "no_room",
          "no worker has room for the sandbox of the session; retry later",
          { "Retry-After": "5" },
        );
      session.sandbox = "awake";
      wait = none ? BEGINS : WAKES;
    }
  }
  used.set(sid, Date.now());
  return {
    root: rootOf(session),
    waits: { "X-Mock-Wait": String(wait) },
    // Whether the session has no sandbox, and so no files.
    none: !session.sandbox || session.sandbox === "lost",
  };
}

// within runs a workspace read or write, and rejects a bad path as the API
// does.
function within(work) {
  try {
    return work();
  } catch (error) {
    if (error instanceof workspace.NoSuchFile) notFound();
    if (error instanceof workspace.NotADirectory)
      refuse(400, "not_a_directory", "the path does not name a directory");
    if (error instanceof workspace.IsADirectory)
      refuse(400, "is_a_directory", "the path names a directory");
    throw error;
  }
}

// pathOf returns the path that a request names, which must stay below the
// workspace.
function pathOf(query) {
  const path = query.get("path") ?? "";
  const names = path === "" ? [] : path.split("/");
  if (names.some((name) => name === "" || name === "." || name === ".."))
    invalid(
      "path must be a relative path below the workspace, such as src/main.go",
    );
  return path;
}

// A directory of the workspace lists its entries, a page at a time.
route("GET", "/v1/sessions/{sid}/files", ({ who, query }, sid) => {
  const { root, waits } = filesOf(who, sid, "reads");
  const limit = page(query, "limit", LISTED, 1000);
  const listed = within(() =>
    workspace.list(root, pathOf(query), query.get("after") ?? "", limit),
  );
  return [200, listed, waits];
});
// Finds the files and directories whose names contain the query.
route("GET", "/v1/sessions/{sid}/files/search", ({ who, query }, sid) => {
  const { root, waits } = filesOf(who, sid, "reads");
  const wanted = text(query.get("query")).trim();
  if (!wanted) invalid("query is required");
  const limit = page(query, "limit", FOUND, 1000);
  return [200, workspace.search(root, wanted, limit), waits];
});
// The bytes of a file are a download: see download().
route("GET", "/v1/sessions/{sid}/files/content", ({ who, query }, sid) => {
  const { root, waits } = filesOf(who, sid, "reads");
  const entry = within(() => workspace.stat(root, pathOf(query)));
  if (entry.type !== "file")
    refuse(400, "is_a_directory", "the path names a directory");
  return [200, entry, waits];
});
// So is a directory as an archive.
route("GET", "/v1/sessions/{sid}/files/archive", ({ who, query }, sid) => {
  const { root, waits, none } = filesOf(who, sid, "reads");
  if (none) notFound();
  const entry = within(() => workspace.stat(root, pathOf(query)));
  if (entry.type !== "directory")
    refuse(400, "not_a_directory", "the path does not name a directory");
  return [200, entry, waits];
});
// The request body is the file, which replaces any file at the path. Only
// whoever may send the session messages may write to its workspace.
route(
  "PUT",
  "/v1/sessions/{sid}/files/content",
  ({ who, body: file, query }, sid) => {
    const path = pathOf(query);
    if (!path) invalid("path must name a file");
    if (file.size > db.config.maxFileBytes)
      refuse(
        413,
        "file_too_large",
        "the file is larger than a file of a workspace may be",
      );
    const { root, waits } = filesOf(who, sid, "sends");
    const { entry, replaced } = within(() =>
      workspace.write(root, path, file, Date.now()),
    );
    return [replaced ? 200 : 201, entry, waits];
  },
);

// The body of an upload is the file, and the query names it.
route(
  "POST",
  "/v1/sessions/{sid}/attachments",
  ({ who, body: file, query }, sid) => {
    const session = withSession(who, sid, "sends");
    const name = fileName(query.get("name"));
    if (!name) invalid("name must be the name of the file");
    if (!db.config.maxAttachments)
      refuse(
        403,
        "attachments_disabled",
        "the installation takes no attachments",
      );
    if (file.size > db.config.maxAttachmentBytes)
      refuse(
        413,
        "attachment_too_large",
        "the file is larger than an attachment may be",
      );
    if (session.ended_at) refuse(409, "session_ended", "the session has ended");
    const attachment = {
      id: uuid7(),
      session_id: sid,
      name,
      media_type: file.type.split(";")[0].trim() || "application/octet-stream",
      size: file.size,
      created_by: who.id,
      created_at: iso(),
    };
    db.attachments.push(attachment);
    uploads.set(attachment.id, file);
    const { id, media_type, size } = attachment;
    return [201, { id, name, media_type, size }];
  },
);
route("POST", "/v1/sessions/{sid}/messages", ({ who, body }, sid) => {
  const session = withSession(who, sid, "sends");
  const request = decode(body, ["text", "attachments", "action"]);
  const files = request.attachments ?? [];
  if (!Array.isArray(files) || !files.every((id) => UUID.test(id)))
    invalid("request body is not valid JSON for this endpoint");
  const words = text(request.text);
  if (!words && !files.length)
    invalid("text is required, unless the message carries attachments");
  if (files.length > db.config.maxAttachments)
    refuse(
      400,
      "too_many_attachments",
      "the message carries more attachments than a message may",
    );
  const turn = accept(session, who, words, chosen(), files, request.action);
  return [202, files.length ? { ...turn, attachments: carried(turn) } : turn];
});
route("GET", "/v1/sessions/{sid}/turns", ({ who, query }, sid) => {
  withSession(who, sid, "reads");
  const limit = page(query, "limit", 20, 100);
  const before = page(query, "before", 2147483647, 2147483647);
  const turns = db.turns
    .filter((turn) => turn.session_id === sid && turn.seq < before)
    .sort((a, b) => b.seq - a.seq)
    .slice(0, limit);
  return [200, { turns: turns.map(turnRecord) }];
});

route("GET", "/v1/turns/{tid}", ({ who }, tid) => [
  200,
  turnRecord(withTurn(who, tid, "reads")),
]);
route("POST", "/v1/turns/{tid}/cancel", ({ who }, tid) => {
  const turn = withTurn(who, tid, "controls");
  if (turn.ended_at) {
    if (turn.state !== "cancelled")
      refuse(409, "turn_ended", "the turn has ended");
    return [200, turn];
  }
  if (turn.state === "queued") {
    // A queued turn ends at once.
    cancel(turn);
    end(turn, "cancelled");
    return [200, turn];
  }
  // A running turn is told to stop, and ends when its harness has stopped.
  if (!turn.cancel_requested_at) {
    turn.cancel_requested_at = iso();
    setTimeout(() => cancel(turn), 500 * mock.speed);
  }
  return [202, turn];
});
route("POST", "/v1/turns/{tid}/approvals/{rid}", ({ who, body }, tid, rid) => {
  const turn = withTurn(who, tid, "controls");
  const chosen = decode(body, ["option_id"]);
  const asked = approvalsOf.get(tid)?.get(rid);
  if (!asked) notFound();
  if (!asked.request.options.some((option) => option.id === chosen.option_id))
    invalid("option_id must be the ID of one of the request's options");
  if (turn.ended_at) refuse(409, "turn_ended", "the turn has ended");
  if (asked.answered || asked.resolved)
    refuse(
      409,
      "approval_answered",
      "the approval request already has an answer",
    );
  Object.assign(asked, {
    answered: true,
    optionID: chosen.option_id,
    by: who.id,
  });
  asked.settle?.();
  return [202, { id: rid, option_id: chosen.option_id }];
});
route(
  "POST",
  "/v1/turns/{tid}/surfaces/{sid}/answer",
  ({ who, body }, tid, sid) => {
    const turn = withTurn(who, tid, "controls");
    const given = decode(body, ["text", "action", "data"]);
    const words = text(given.text);
    const object = (value) =>
      value === undefined ||
      (typeof value === "object" && value !== null && !Array.isArray(value));
    if (
      !words ||
      !object(given.action) ||
      !object(given.data) ||
      (given.action &&
        (typeof given.action.name !== "string" ||
          !given.action.name ||
          !object(given.action.context)))
    )
      invalid("request body is not valid JSON for this endpoint");
    const asked = surfacesOf.get(tid)?.get(sid);
    if (!asked) notFound();
    if (turn.ended_at) refuse(409, "turn_ended", "the turn has ended");
    if (asked.answer)
      refuse(409, "surface_answered", "the surface already has an answer");
    asked.answer = {
      text: words,
      ...(given.action && {
        action: {
          name: given.action.name,
          ...(given.action.context && { context: given.action.context }),
        },
      }),
      ...(given.data && { data: given.data }),
      by: who.id,
    };
    asked.settle?.();
    const { text: said, action, data } = asked.answer;
    return [
      202,
      { surface: sid, request: asked.request, text: said, action, data },
    ];
  },
);
// The file of an attachment is a download: see download().
route("GET", "/v1/attachments/{id}", ({ who }, id) => {
  const attachment = one(db.attachments, id);
  const session = one(db.sessions, attachment.session_id);
  mayWith(who, session, attachment.created_by, "reads");
  // The files are kept until their session ends.
  if (session.ended_at) notFound();
  return [200, attachment];
});
// The events of a turn are a stream: see open().
route("GET", "/v1/turns/{tid}/events", ({ who }, tid) => [
  200,
  withTurn(who, tid, "reads"),
]);
// ---- A2A ------------------------------------------------------------------

// Every agent is also an agent of the A2A protocol, at /a2a/agents/{id} over
// HTTP+JSON. The mock answers what the web UI asks there, and always as a
// caller of the activity extension is answered: a task has its turn in its
// metadata, and each event of a stream has the turn's event that it tells.
const ACTIVITY =
  "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md";
const STRUCTURED_INPUT =
  "https://github.com/a2aproject/experimental-ext-structured-input/tree/main/v1";
const A2UI = "application/a2ui+json";
const TASK_STATES = {
  queued: "TASK_STATE_SUBMITTED",
  running: "TASK_STATE_WORKING",
  completed: "TASK_STATE_COMPLETED",
  failed: "TASK_STATE_FAILED",
  cancelled: "TASK_STATE_CANCELED",
  expired: "TASK_STATE_REJECTED",
};

// The protocol's errors that the mock answers with, by their reasons: the
// HTTP status of each, and its status in words.
const DECLINED = {
  INVALID_PARAMS: [400, "INVALID_ARGUMENT"],
  CONTENT_TYPE_NOT_SUPPORTED: [400, "INVALID_ARGUMENT"],
  UNSUPPORTED_OPERATION: [400, "FAILED_PRECONDITION"],
  TASK_NOT_CANCELABLE: [400, "FAILED_PRECONDITION"],
  UNAUTHORIZED: [403, "PERMISSION_DENIED"],
  TASK_NOT_FOUND: [404, "NOT_FOUND"],
  SERVER_ERROR: [500, "INTERNAL"],
};

// declined refuses a request with one of the protocol's errors. code is the
// code of the API's own error for the refusal, if it has one.
function declined(reason, message, code) {
  const [status, name] = DECLINED[reason];
  const refusal = new Refusal(status, "", message);
  refusal.response.body = {
    error: {
      code: status,
      status: name,
      message,
      details: [
        {
          "@type": "type.googleapis.com/google.rpc.ErrorInfo",
          reason,
          domain: "a2a-protocol.org",
          metadata: { timestamp: iso(), ...(code && { code }) },
        },
      ],
    },
  };
  throw refusal;
}

// The API's refusals as the protocol has them, by their codes: the reason
// of each, and its message unless it is the API's.
const REFUSED = {
  forbidden: ["UNAUTHORIZED"],
  session_busy: [
    "UNSUPPORTED_OPERATION",
    "the context has a task that has not ended",
  ],
  session_ended: ["UNSUPPORTED_OPERATION", "the context has ended"],
  queue_full: ["SERVER_ERROR", "too many tasks are queued; retry later"],
  unknown_attachment: [
    "INVALID_PARAMS",
    "a file's url names an attachment that the context does not have, or that a message carries already",
  ],
};

// overA2A does the act, and declines as the protocol does what the act
// refuses as the API does.
function overA2A(act) {
  try {
    return act();
  } catch (error) {
    const { code, message } =
      error instanceof Refusal ? error.response.body : {};
    const [reason, words = message] = REFUSED[code] ?? [];
    if (!reason) throw error;
    return declined(reason, words, code);
  }
}

// served returns the agent of an A2A request, if the caller may see it.
function served(who, aid) {
  const agent = one(db.agents, aid);
  inProject(who, agent.project_id, "project.view");
  return agent;
}

// taskIn returns the agent's turn that the task ID names. A caller is not
// told of the tasks that it may not read.
function taskIn(who, agent, tid) {
  const turn = db.turns.find((other) => other.id === tid);
  const session =
    turn && db.sessions.find((other) => other.id === turn.session_id);
  const missing = () => declined("TASK_NOT_FOUND", "no such task");
  if (!session || session.agent_id !== agent.id) missing();
  try {
    mayWith(who, session, turn.created_by, "reads");
  } catch (error) {
    if (!(error instanceof Refusal)) throw error;
    missing();
  }
  return turn;
}

// controlled returns the agent's turn that the task ID names, if the caller
// may stop it and answer its requests.
function controlled(who, agent, tid) {
  const turn = taskIn(who, agent, tid);
  const session = db.sessions.find((other) => other.id === turn.session_id);
  overA2A(() => mayWith(who, session, turn.created_by, "controls"));
  return turn;
}

// taskOf returns the turn as a task: its status, and the turn itself, for the
// activity extension. The items of a turn that has not ended are what its
// events amount to so far, and a turn that waits in the queue has the place
// there that its events told last.
function taskOf(turn, withItems = true) {
  const record = turnRecord(turn);
  const events = eventsOf.get(turn.id) || [];
  if (!turn.ended_at) record.items = assemble(events);
  if (!withItems) delete record.items;
  const placed = events.findLast((event) => event.type === "turn.queued");
  if (turn.state === "queued" && placed)
    record.position = JSON.parse(placed.data).position;
  const waits = record.approvals?.length || record.surfaces?.length;
  return {
    id: turn.id,
    contextId: turn.session_id,
    status: {
      state: waits ? "TASK_STATE_INPUT_REQUIRED" : TASK_STATES[turn.state],
      timestamp: turn.ended_at ?? turn.started_at ?? turn.created_at,
    },
    metadata: { [ACTIVITY]: record },
  };
}

// actedBy returns the A2UI action that a part of a message reports, if it
// reports one.
function actedBy(part) {
  const marked = part.mediaType === A2UI || part.metadata?.mimeType === A2UI;
  return marked ? part.data?.action : undefined;
}

// wordsOf returns the text of a message: its text parts, with a blank line
// between them.
const wordsOf = (message) =>
  (message.parts ?? [])
    .filter((part) => typeof part.text === "string" && part.text)
    .map((part) => part.text)
    .join("\n\n");

// leftOn returns the data of the surface as the message's metadata has it,
// if a person changed it.
const leftOn = (message, surface) =>
  message.metadata?.a2uiRendererDataModel?.surfaces?.[surface];

// answer takes the message as the answer to a request for which the task's
// turn waits, and returns the turn: to the request that the message names,
// an approval request by the ID of a structured input or a surface by an
// action, or else to the oldest. An answer that is not taken changes
// nothing.
function answer(who, agent, message) {
  const turn = controlled(who, agent, message.taskId);
  if (turn.ended_at)
    declined("UNSUPPORTED_OPERATION", "the task has ended", "turn_ended");
  const approvals = [...(approvalsOf.get(turn.id)?.values() || [])].filter(
    (asked) => !asked.answered && !asked.resolved,
  );
  const surfaces = [...(surfacesOf.get(turn.id)?.values() || [])].filter(
    (asked) => !asked.answer,
  );
  if (!approvals.length && !surfaces.length)
    declined("UNSUPPORTED_OPERATION", "the task waits for no answer");
  const parts = message.parts ?? [];
  const words = wordsOf(message).trim();
  const approve = (asked, chosen) => {
    const option = asked?.request.options.find((each) => chosen(each));
    if (!option) return;
    Object.assign(asked, { answered: true, optionID: option.id, by: who.id });
    asked.settle?.();
  };
  const say = (asked, action) => {
    const data = leftOn(message, asked.id);
    asked.answer = {
      text: words || action?.userMessage || action.name,
      ...(action && {
        action: {
          name: action.name,
          ...(action.context && { context: action.context }),
        },
      }),
      ...(data && { data }),
      by: who.id,
    };
    asked.settle?.();
  };
  const input = parts.find(
    (part) => part.metadata?.[STRUCTURED_INPUT]?.type === "structured_input",
  );
  const action = parts.map(actedBy).find(Boolean);
  if (input) {
    const id = input.metadata[STRUCTURED_INPUT].id;
    approve(
      id ? approvals.find((asked) => asked.request.id === id) : approvals[0],
      (option) => option.id === input.data?.option,
    );
  } else if (action) {
    const asked = surfaces.find((each) => each.id === action.surfaceId);
    if (asked && action.name) say(asked, action);
  } else if (approvals.length) {
    const typed = words.toLowerCase();
    approve(
      approvals[0],
      (option) =>
        option.id.toLowerCase() === typed ||
        option.name.toLowerCase() === typed,
    );
  } else if (words) {
    say(surfaces[0]);
  }
  return turn;
}

route("POST", "/a2a/agents/{aid}/message:send", ({ who, body }, aid) => {
  const agent = served(who, aid);
  const message = body?.message;
  if (!message?.messageId)
    declined("INVALID_PARAMS", "message.messageId is required");
  if (message.taskId)
    return [200, { task: taskOf(answer(who, agent, message)) }];
  // The web UI starts its sessions before it sends them messages.
  const session = db.sessions.find((other) => other.id === message.contextId);
  if (!session || session.agent_id !== agent.id)
    declined(
      "INVALID_PARAMS",
      "message.contextId is not a context of the agent",
    );
  overA2A(() => mayWith(who, session, null, "sends"));
  const parts = message.parts ?? [];
  // The attachments of the session, by the addresses at which they are read.
  const files = parts.flatMap((part) =>
    typeof part.url === "string"
      ? [part.url.split("/v1/attachments/")[1] ?? ""]
      : [],
  );
  const most = db.config.maxAttachments;
  if (files.length && !most)
    declined(
      "CONTENT_TYPE_NOT_SUPPORTED",
      "the installation takes no files in messages",
      "attachments_disabled",
    );
  if (files.length > most)
    declined(
      "INVALID_PARAMS",
      `a message carries at most ${most} files`,
      "too_many_attachments",
    );
  const action = parts.map(actedBy).find(Boolean);
  const drew =
    action &&
    db.turns.find((turn) => turn.id === message.referenceTaskIds?.[0]);
  if (action && (drew?.session_id !== session.id || !drew.ended_at))
    declined(
      "INVALID_PARAMS",
      "action.turn must be an ended turn of the session",
      "invalid_request",
    );
  const data = action && leftOn(message, action.surfaceId);
  const words = wordsOf(message) || action?.userMessage || action?.name || "";
  if (!words && !files.length)
    declined("INVALID_PARAMS", "message.parts must have text or a file");
  const turn = overA2A(() =>
    accept(
      session,
      who,
      words,
      chosen(),
      files,
      action && {
        turn: drew.id,
        surface: action.surfaceId,
        name: action.name,
        ...(action.context && { context: action.context }),
        ...(data && { data }),
      },
    ),
  );
  return [200, { task: taskOf(turn) }];
});
// The stream of a task that has not ended: see subscribe().
route("GET", "/a2a/agents/{aid}/tasks/{tid}:subscribe", ({ who }, aid, tid) => {
  const turn = taskIn(who, served(who, aid), tid);
  if (turn.ended_at)
    declined("UNSUPPORTED_OPERATION", "the task has ended", "turn_ended");
  return [200, turn];
});
// A running turn is told to stop, and the API answers once it has: see
// stop().
route("POST", "/a2a/agents/{aid}/tasks/{tid}:cancel", ({ who }, aid, tid) => {
  const turn = controlled(who, served(who, aid), tid);
  if (turn.ended_at) {
    if (turn.state !== "cancelled")
      declined("TASK_NOT_CANCELABLE", "the task has ended", "turn_ended");
  } else if (turn.state === "queued") {
    // A queued turn ends at once.
    cancel(turn);
    end(turn, "cancelled");
  } else if (!turn.cancel_requested_at) {
    turn.cancel_requested_at = iso();
    setTimeout(() => cancel(turn), 500 * mock.speed);
  }
  return [200, taskOf(turn)];
});
route("GET", "/a2a/agents/{aid}/tasks/{tid}", ({ who }, aid, tid) => [
  200,
  taskOf(taskIn(who, served(who, aid), tid)),
]);
route("GET", "/a2a/agents/{aid}/tasks", ({ who, query }, aid) => {
  const agent = served(who, aid);
  const size = Number(query.get("pageSize") || 50);
  const before = Number(query.get("pageToken") || 2147483647);
  if (!(size >= 1 && size <= 100))
    declined("INVALID_PARAMS", "pageSize must be between 1 and 100");
  if (!(before >= 1))
    declined("INVALID_PARAMS", "pageToken is not the token of a page");
  // A context that the caller may not read, or that is not the agent's, has
  // no tasks.
  const session = db.sessions.find(
    (other) => other.id === query.get("contextId"),
  );
  let all = [];
  if (session?.agent_id === agent.id) {
    try {
      mayWith(who, session, null, "reads");
      all = db.turns
        .filter((turn) => turn.session_id === session.id)
        .sort((a, b) => b.seq - a.seq);
    } catch (error) {
      if (!(error instanceof Refusal)) throw error;
    }
  }
  const turns = all.filter((turn) => turn.seq < before).slice(0, size);
  const more = turns.length > 0 && turns.at(-1).seq > 1;
  return [
    200,
    {
      tasks: turns.map((turn) =>
        taskOf(turn, query.get("includeArtifacts") === "true"),
      ),
      nextPageToken: more ? String(turns.at(-1).seq) : "",
      pageSize: size,
      totalSize: all.length,
    },
  ];
});

// The changes of a project are a stream too: see watch().
route("GET", "/v1/projects/{pid}/events", ({ who }, pid) => [
  200,
  inProject(who, pid, "project.view"),
]);

route("GET", "/v1/projects/{pid}/providers", ({ who }, pid) => {
  inProject(who, pid, "project.view");
  return [
    200,
    {
      providers: db.providers
        .filter((provider) => provider.project_id === pid)
        .map(providerRecord),
    },
  ];
});
route("GET", "/v1/projects/{pid}/secret-stores", ({ who }, pid) => {
  inProject(who, pid, "project.view");
  return [
    200,
    {
      secret_stores: db.stores
        .filter((store) => store.project_id === pid)
        .map(storeRecord),
    },
  ];
});
route("GET", "/v1/harnesses", () => [
  200,
  { harnesses: [...db.config.harnesses].sort().map((name) => ({ name })) },
]);

// request answers one request of the API: {status, headers, body}.
export function request(method, path, { token = "", body = null } = {}) {
  const [plain, search = ""] = path.split("?");
  try {
    const who = identify(token);
    const found = routes
      .map((candidate) => ({
        candidate,
        match: candidate.method === method && plain.match(candidate.pattern),
      }))
      .find((each) => each.match);
    if (plain !== "/v1/me") allowed(who);
    if (!found) notFound();
    const [status, answer, headers = {}] = found.candidate.handler(
      { who, body, query: new URLSearchParams(search) },
      ...found.match.slice(1).map(decodeURIComponent),
    );
    // A sandbox that was woken for its files shows as awake.
    if (method !== "GET" || Number(headers["X-Mock-Wait"]) > 0) changed();
    return { status, headers, body: answer == null ? null : copy(answer) };
  } catch (error) {
    if (error instanceof Refusal) return copy(error.response);
    console.error("mock: request failed", method, path, error);
    return {
      status: 500,
      headers: {},
      body: { code: "internal", message: "internal error" },
    };
  }
}

// download answers the GETs of attachments and of workspace files and
// archives, with the API's response, and with the file if the request
// succeeds. An example-data file is made when it is read.
export async function download(path, { token = "" } = {}) {
  const response = request("GET", path, { token });
  if (response.status !== 200) return { response };
  const [plain, search = ""] = path.split("?");
  const of = plain.match(/^\/v1\/sessions\/([^/]+)\/files\/(content|archive)$/);
  let { id, name, media_type } = response.body;
  let file;
  if (!of) {
    file = uploads.get(id) ?? (await bytesOf(response.body));
  } else {
    // A file of a workspace, or a directory of it as an archive.
    const root = rootOf(one(db.sessions, of[1]));
    const at = new URLSearchParams(search).get("path") ?? "";
    if (of[2] === "content") {
      file = await workspace.read(root, at);
      media_type = file.type || "application/octet-stream";
    } else {
      name ||= "workspace";
      file = await workspace.archive(root, at, name);
      name += ".zip";
      media_type = "application/zip";
    }
  }
  return {
    response: {
      status: 200,
      headers: {
        ...response.headers,
        "Content-Type": media_type,
        "Content-Disposition": `attachment; filename*=UTF-8''${encodeURIComponent(name)}`,
      },
      body: null,
    },
    file,
  };
}

// open answers GET /v1/turns/{id}/events. If the request is rejected, it
// returns the response. Otherwise it calls onEvent with each event after the
// one named by after, as they happen, and onEnd after the turn's last event.
// The returned close() ends the stream, as a client that disconnects does.
export function open(turnID, { token = "", after = "" } = {}, onEvent, onEnd) {
  const response = request("GET", `/v1/turns/${turnID}/events`, { token });
  if (response.status !== 200) return { response };
  const events = () => eventsOf.get(turnID) || [];
  let next = 0;
  if (after) {
    const at = events().findIndex((event) => event.id === after);
    if (!/^\d+-\d+$/.test(after))
      return {
        response: {
          status: 400,
          headers: {},
          body: {
            code: "invalid_request",
            message: "Last-Event-ID is not an event ID",
          },
        },
      };
    next = at + 1;
  }
  let closed = false;
  const close = () => {
    closed = true;
    watchers.get(turnID)?.delete(pump);
  };
  function pump() {
    if (closed) return;
    const list = events();
    while (next < list.length) {
      const event = list[next++];
      onEvent({ ...event });
      if (closed) return;
      if (LAST.has(event.type)) {
        close();
        onEnd();
        return;
      }
    }
    // If an ended turn's events are gone, its last event is made from the
    // turn's record.
    const turn = db.turns.find((other) => other.id === turnID);
    if (turn.ended_at) {
      const [type, data] = last(turn);
      onEvent({ id: "", type, data: JSON.stringify(data) });
      close();
      onEnd();
    }
  }
  if (!watchers.has(turnID)) watchers.set(turnID, new Set());
  watchers.get(turnID).add(pump);
  queueMicrotask(pump);
  return {
    response: {
      status: 200,
      headers: { "Content-Type": "text/event-stream" },
      body: null,
    },
    close,
  };
}

// subscribe answers GET /a2a/agents/{id}/tasks/{task}:subscribe. If the
// request is rejected, it returns the response. Otherwise it calls onEvent
// with the task as it is, and then with each event of its turn from then on,
// as an event of the task's stream that has the turn's event in its
// metadata. A piece of text that begins an item says so. It calls onEnd
// after the turn's last event, or where the turn waits for a person. The
// returned close() ends the stream, as a client that disconnects does.
export function subscribe(
  agentID,
  taskID,
  { token = "" } = {},
  onEvent,
  onEnd,
) {
  const path = `/a2a/agents/${agentID}/tasks/${taskID}:subscribe`;
  const response = request("GET", path, { token });
  if (response.status !== 200) return { response };
  const turn = db.turns.find((other) => other.id === taskID);
  const events = () => eventsOf.get(taskID) || [];
  // The events that the task's items are made of so far.
  let next = events().length;
  const first = taskOf(turn);
  const items = first.metadata[ACTIVITY].items;
  const waits = () => taskOf(turn).status.state === "TASK_STATE_INPUT_REQUIRED";
  let closed = false;
  const close = () => {
    closed = true;
    watchers.get(taskID)?.delete(pump);
  };
  const send = (update) => onEvent({ data: JSON.stringify(update) });
  const finish = () => {
    close();
    onEnd();
  };
  function pump() {
    if (closed) return;
    const list = events();
    while (next < list.length) {
      const event = list[next++];
      const data = JSON.parse(event.data);
      const said = /\.delta$/.test(event.type);
      const before = items.length;
      addItem(items, event.type, data);
      if (said && items.length > before) data.begins = true;
      const status = taskOf(turn).status;
      const about = { taskId: turn.id, contextId: turn.session_id };
      const metadata = { [ACTIVITY]: { type: event.type, data } };
      send(
        event.type === "message.delta"
          ? {
              artifactUpdate: {
                ...about,
                artifact: {
                  artifactId: "response",
                  name: "response",
                  parts: [{ text: data.text }],
                },
                append: true,
                metadata,
              },
            }
          : { statusUpdate: { ...about, status, metadata } },
      );
      if (closed) return;
      const asks = ["approval.requested", "surface.waiting"];
      if (LAST.has(event.type) || (asks.includes(event.type) && waits()))
        return finish();
    }
  }
  if (!watchers.has(taskID)) watchers.set(taskID, new Set());
  watchers.get(taskID).add(pump);
  queueMicrotask(() => {
    if (closed) return;
    send({ task: first });
    // A task that waits has no more to tell, and neither has one that ended
    // since the request was accepted.
    if (turn.ended_at || waits()) return finish();
    pump();
  });
  return {
    response: {
      status: 200,
      headers: { "Content-Type": "text/event-stream" },
      body: null,
    },
    close,
  };
}

// stop answers POST /a2a/agents/{id}/tasks/{task}:cancel: with the task once
// its turn has ended, as the API does for a turn that is told to stop.
export async function stop(agentID, taskID, { token = "" } = {}) {
  const path = `/a2a/agents/${agentID}/tasks/${taskID}`;
  const response = request("POST", path + ":cancel", { token });
  const turn = db.turns.find((other) => other.id === taskID);
  if (response.status !== 200 || turn.ended_at) return response;
  await new Promise((resolve) => {
    const ended = () => {
      if (!turn.ended_at) return;
      watchers.get(taskID).delete(ended);
      resolve();
    };
    if (!watchers.has(taskID)) watchers.set(taskID, new Set());
    watchers.get(taskID).add(ended);
  });
  return request("GET", path, { token });
}

// How long a stream of changes stays open, in ms, or up to a quarter longer.
const STREAM_LIFE = 5 * 60 * 1000;

// watch answers GET /v1/projects/{id}/events. If the request is rejected, it
// returns the response. Otherwise it calls onEvent with a "session" event
// for the new state of each project session that changes from then on and
// that the caller may read. The stream ends after a few minutes, so that the
// caller's token and permissions are checked again when the next one opens;
// onEnd is called then. The returned close() ends the stream earlier.
export function watch(
  projectID,
  { token = "" } = {},
  onEvent,
  onEnd = () => {},
) {
  const response = request("GET", `/v1/projects/${projectID}/events`, {
    token,
  });
  if (response.status !== 200) return { response };
  const who = identify(token);
  const held = who.admin ? PERMISSIONS : permissionsOf(projectID, who);
  const all = held.includes("sessions.view_all");
  const own = held.includes("sessions.run");
  const feed = {
    project: projectID,
    sees: (session) => all || (own && session.created_by === who.id),
    onEvent,
  };
  feeds.add(feed);
  const life = setTimeout(
    () => {
      feeds.delete(feed);
      onEnd();
    },
    STREAM_LIFE * (1 + Math.random() / 4),
  );
  const close = () => {
    clearTimeout(life);
    feeds.delete(feed);
  };
  return {
    response: {
      status: 200,
      headers: { "Content-Type": "text/event-stream" },
      body: null,
    },
    close,
  };
}

// ---- The controls of the mock ---------------------------------------------

export function reset() {
  // Drop the pending change notices about the old data.
  clearTimeout(telling);
  telling = 0;
  db = seed(Date.now());
  eventsOf = new Map();
  watchers = new Map();
  approvalsOf = new Map();
  surfacesOf = new Map();
  serversOf = new Map();
  runs = new Map();
  feeds = new Set();
  told = null;
  uploads = new Map();
  used = new Map();
  mock.room = true;
  workspace.forget();
  for (const left of db.live) {
    const turn = db.turns.find((other) => other.id === left.turn);
    emit(turn.id, "turn.started", {});
    run(turn, script(left.script, turn.text), {
      answers: left.answers,
      instant: true,
      asks: true,
    });
  }
  // What the turns above play up to where they wait is the data's starting
  // state, not a change to it.
  setTimeout(() => {
    told = new Map(
      db.sessions.map((session) => [
        session.id,
        JSON.stringify(sessionRecord(session)),
      ]),
    );
  }, 0);
}

// accounts lists the accounts of the mock's identity provider, for its
// sign-in page.
export function accounts() {
  return Object.entries(db.accounts).map(([token, account]) => ({
    token,
    ...account,
  }));
}

export function setIdentityProvider(on) {
  db.config.idp = on;
}

// setLimits sets the largest attachment in bytes and the most attachments
// per message, 0 for an installation that accepts none, and, if fileBytes is
// given, the largest file that can be uploaded to a workspace.
export function setLimits(bytes, files, fileBytes = db.config.maxFileBytes) {
  Object.assign(db.config, {
    maxAttachmentBytes: bytes,
    maxAttachments: files,
    maxFileBytes: fileBytes,
  });
}

reset();
setInterval(lull, 2500);
