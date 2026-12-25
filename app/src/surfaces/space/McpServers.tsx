import { useQueryClient, useSuspenseQuery } from "@tanstack/react-query";
import {
  linkOptions,
  notFound,
  useNavigate,
  useParams,
} from "@tanstack/react-router";
import { Plug, SquareTerminal } from "lucide-react";
import { useState } from "react";
import type {
  Agent,
  McpServer,
  McpServerDraft,
  Versioned,
} from "../../client/api.ts";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { editsIn } from "../../shell/roles.ts";
import { Field, TextArea, TextInput } from "../../ui/Field.tsx";
import { Segmented } from "../../ui/Segmented.tsx";
import { Select } from "../../ui/Select.tsx";
import { agentsQuery } from "../agents/queries.ts";
import { serverCheckQuery } from "./checks.ts";
import { Form } from "./Form.tsx";
import { latest, serverQuery, serversQuery } from "./queries.ts";
import { Registry } from "./Registry.tsx";
import styles from "./Registry.module.css";
import { Headers } from "./Values.tsx";
import { Carried, Facts, Pairs, View } from "./View.tsx";
import {
  headersFrom,
  headersOf,
  kindsOf,
  wrongName,
  wrongWith,
} from "./values.ts";

const transports = [
  { value: "http", name: "At a URL" },
  { value: "stdio", name: "A command in the sandbox" },
] as const;

const auths = [
  { value: "headers", name: "The headers below, if any" },
  { value: "sender", name: "The sender's own token" },
] as const;

// The MCP servers of a space: each with where it is or what runs it, how
// many agents use it, and for the space's editors, who check it, whether
// one at a URL answers.
export function McpServers() {
  const { space } = useParams({ from: "/window/s/$space/manage/mcp-servers" });
  const { server: chosen } = useParams({ strict: false });
  const api = useApi();
  // The route found the space.
  const edits = editsIn(useMe(), useSpace()!);
  const servers = useSuspenseQuery(serversQuery(api, space)).data;
  const agents = useSuspenseQuery(agentsQuery(api, space)).data;
  return (
    <Registry
      title="MCP servers"
      listed="tools"
      none="No MCP servers yet"
      about="Agents get their tools from MCP servers, at a URL or as a command that runs in the sandbox."
      finding="Find a server"
      items={servers}
      known={(server) => [server.name, server.url ?? server.command]}
      chosen={chosen}
      adds={
        edits
          ? linkOptions({
              to: "/s/$space/manage/mcp-servers/new",
              params: { space },
            })
          : undefined
      }
      line={(server) => ({
        to: linkOptions({
          to: "/s/$space/manage/mcp-servers/$server",
          params: { space, server: server.id },
        }),
        ...(server.transport === "stdio"
          ? {
              glyph: SquareTerminal,
              where: [server.command, ...(server.args ?? [])].join(" "),
              carries: "—",
            }
          : {
              glyph: Plug,
              where: server.url ?? "",
              carries: carried(server),
            }),
        users: usersOf(server, agents),
        local: server.transport === "stdio",
        check:
          edits && server.transport !== "stdio"
            ? serverCheckQuery(api, server)
            : undefined,
      })}
    />
  );
}

function usersOf(server: McpServer, agents: Agent[]): Agent[] {
  return agents.filter((agent) => agent.mcp_servers?.includes(server.id));
}

// What the requests to a server at a URL carry, in a few words.
function carried({ auth, headers = [] }: McpServer): string {
  if (auth === "user_token") return "Sender's token";
  return headers.length === 0
    ? "No headers"
    : headers.length === 1
      ? "1 header"
      : `${headers.length} headers`;
}

// A server that is not registered yet, for the person to fill in.
export function NewMcpServer() {
  return <ServerForm key="new" />;
}

// The server of the address. The space's editors change it, as it was read
// when the form opened, and the others read it as it is now.
export function OneMcpServer() {
  const { space, server } = useParams({
    from: "/window/s/$space/manage/mcp-servers/$server",
  });
  const api = useApi();
  const read = useSuspenseQuery(serverQuery(api, server));
  const listed = useSuspenseQuery(serversQuery(api, space));
  // The route found the space.
  const edits = editsIn(useMe(), useSpace()!);
  if (edits) {
    return (
      <ServerForm key={`${server}:${read.data.version}`} read={read.data} />
    );
  }
  const now = latest(listed, read);
  // It was deleted while it was read.
  if (!now) throw notFound();
  return <ServerView server={now} />;
}

// A server for those who read it: where it is with what the requests to it
// carry, or the command that runs it in the sandbox.
function ServerView({ server }: { server: McpServer }) {
  const navigate = useNavigate();
  const agents = useSuspenseQuery(agentsQuery(useApi(), server.space)).data;
  const command = server.transport === "stdio";
  return (
    <View
      title={server.name}
      close={() =>
        void navigate({
          to: "/s/$space/manage/mcp-servers",
          params: { space: server.space },
        })
      }
      users={usersOf(server, agents)}
      id={server.id}
      at={server.updated_at ?? ""}
    >
      <dt>Transport</dt>
      <dd>
        {transports.find(({ value }) => value === server.transport)?.name}
      </dd>
      {command ? (
        <>
          <dt>Command</dt>
          <dd>
            <code>{server.command}</code>
          </dd>
          <dt>Arguments</dt>
          <dd>
            {server.args?.length ? (
              <ul className={styles.lines}>
                {server.args.map((arg, at) => (
                  // Arguments have their places, and may be alike.
                  <li key={at}>
                    <code>{arg}</code>
                  </li>
                ))}
              </ul>
            ) : (
              "None"
            )}
          </dd>
          <dt>Environment</dt>
          <dd>
            <Pairs
              pairs={Object.entries(server.env ?? {}).map(([name, value]) => ({
                name,
                has: <code>{value}</code>,
              }))}
            />
          </dd>
        </>
      ) : (
        <>
          <dt>URL</dt>
          <dd>
            <code>{server.url}</code>
          </dd>
          {server.auth === "user_token" && (
            <>
              <dt>Authorization</dt>
              <dd>The sender's own token</dd>
            </>
          )}
          <dt>Headers</dt>
          <dd>
            <Carried headers={server.headers} />
          </dd>
        </>
      )}
    </View>
  );
}

// The lines of a text that are not blank.
function lines(text: string): string[] {
  return text
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean);
}

// The environment that the lines give, each as NAME=value, or the line
// that is none.
function environment(text: string): Record<string, string> | { not: string } {
  const env: Record<string, string> = {};
  for (const line of lines(text)) {
    const named = /^([A-Za-z_][A-Za-z0-9_]*)=(.*)$/.exec(line);
    if (!named) return { not: line };
    env[named[1]!] = named[2]!;
  }
  return env;
}

// The form of an MCP server: its name, and where it is with what its
// requests carry, or the command that runs it in the sandbox.
function ServerForm({ read }: { read?: Versioned<McpServer> }) {
  // The route found the space.
  const space = useSpace()!;
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const was = read?.value;
  const agents = useSuspenseQuery(agentsQuery(api, space.name)).data;
  const users = was ? usersOf(was, agents) : [];

  const [name, setName] = useState(was?.name ?? "");
  const [transport, setTransport] = useState<"http" | "stdio">(
    was?.transport === "stdio" ? "stdio" : "http",
  );
  const [url, setUrl] = useState(was?.url ?? "");
  const [auth, setAuth] = useState<"headers" | "sender">(
    was?.auth === "user_token" ? "sender" : "headers",
  );
  const [headers, setHeaders] = useState(() => headersOf(was?.headers));
  const [command, setCommand] = useState(was?.command ?? "");
  const [args, setArgs] = useState((was?.args ?? []).join("\n"));
  const [env, setEnv] = useState(
    Object.entries(was?.env ?? {})
      .map(([name, value]) => `${name}=${value}`)
      .join("\n"),
  );
  const given = environment(env);
  const draft: McpServerDraft = {
    ...(!was && { space: space.name }),
    name: name.trim(),
    ...(transport === "stdio"
      ? {
          transport,
          command: command.trim(),
          args: lines(args),
          env: "not" in given ? {} : given,
        }
      : {
          transport,
          url: url.trim(),
          headers: headersFrom(headers),
          ...(auth === "sender" && { auth: "user_token" }),
        }),
  };
  const wrong = {
    name: name.trim() ? undefined : "Give a name",
    url: url.trim() ? undefined : "Give a URL",
    command: command.trim() ? undefined : "Give a command",
    env:
      "not" in given && typeof given.not === "string"
        ? `“${given.not}” is not NAME=value`
        : undefined,
    // The sender's token is what authorizes the requests then.
    auth:
      auth === "sender" &&
      headers.some((header) => header.name.trim() === "authorization")
        ? "The sender's token takes the place of the authorization header"
        : undefined,
  };
  const listed = () =>
    Promise.all(
      [
        ["mcp-servers", space.name],
        // The agents name the servers that they use.
        ["agents", space.name],
      ].map((queryKey) => queryClient.invalidateQueries({ queryKey })),
    );
  const at = transport === "http";
  return (
    <Form
      kind="MCP server"
      title={was ? was.name : "New MCP server"}
      was={was}
      draft={draft}
      valid={
        !wrong.name &&
        (at
          ? !wrong.url &&
            !wrong.auth &&
            headers.every(
              (header) => !wrongName(header.name) && !wrongWith(header),
            )
          : !wrong.command && !wrong.env)
      }
      // A command is not checked: the harness runs it in the sandbox.
      listed={at ? "tools" : undefined}
      stored={
        was && was.transport !== "stdio"
          ? serverCheckQuery(api, was)
          : undefined
      }
      check={
        at
          ? () => api.checkMcpServer({ ...draft, ...(was && { id: was.id }) })
          : undefined
      }
      save={async () => {
        const saved = was
          ? await api.replaceMcpServer(was.id, draft, read.version)
          : await api.registerMcpServer(draft);
        await listed();
        return saved;
      }}
      remove={
        was &&
        (async () => {
          await api.deleteMcpServer(was.id);
          await listed();
        })
      }
      reread={
        was &&
        (() =>
          queryClient.fetchQuery({ ...serverQuery(api, was.id), staleTime: 0 }))
      }
      toList={() =>
        navigate({
          to: "/s/$space/manage/mcp-servers",
          params: { space: space.name },
        })
      }
      toOne={(id) =>
        navigate({
          to: "/s/$space/manage/mcp-servers/$server",
          params: { space: space.name, server: id },
        })
      }
      users={users}
      blocked={false}
      removing={
        users.length === 0
          ? "No agent uses it."
          : users.length === 1
            ? `The agent ${users[0]!.name} loses it.`
            : `The ${users.length} agents that use it lose it.`
      }
    >
      {(tried) => (
        <>
          <Field name="Name" wrong={tried ? wrong.name : undefined}>
            <TextInput
              aria-invalid={(tried && !!wrong.name) || undefined}
              placeholder="e.g. github"
              value={name}
              onChange={({ currentTarget }) => setName(currentTarget.value)}
            />
          </Field>
          <Field name="Transport" group>
            <div>
              <Segmented
                label="Transport"
                value={transport}
                choices={transports}
                onChange={setTransport}
              />
            </div>
          </Field>
          {at ? (
            <>
              <Field
                name="URL"
                wrong={tried ? wrong.url : undefined}
                note="Over Streamable HTTP. SSE is not supported."
              >
                <TextInput
                  aria-invalid={(tried && !!wrong.url) || undefined}
                  placeholder="https://mcp.example.com/mcp"
                  value={url}
                  onChange={({ currentTarget }) => setUrl(currentTarget.value)}
                />
              </Field>
              <Field
                name="Authorization"
                group
                wrong={tried ? wrong.auth : undefined}
              >
                <Select
                  label="What authorizes the requests"
                  value={auth}
                  choices={auths}
                  onChange={setAuth}
                />
              </Field>
              <Headers
                headers={headers}
                onChange={setHeaders}
                were={kindsOf(was?.headers)}
                store={space.secret_provider !== undefined}
                tried={tried}
              />
            </>
          ) : (
            <>
              <Field
                name="Command"
                wrong={tried ? wrong.command : undefined}
                note="Runs beside the agent in its sandbox, which has npx and uvx."
              >
                <TextInput
                  aria-invalid={(tried && !!wrong.command) || undefined}
                  placeholder="uvx"
                  value={command}
                  onChange={({ currentTarget }) =>
                    setCommand(currentTarget.value)
                  }
                />
              </Field>
              <Field name="Arguments" note="One per line">
                <TextArea
                  value={args}
                  onChange={({ currentTarget }) => setArgs(currentTarget.value)}
                />
              </Field>
              <Field
                name="Environment"
                note="One NAME=value per line. The sandbox gets them as they are, so keep secrets out."
                wrong={tried ? wrong.env : undefined}
              >
                <TextArea
                  aria-invalid={(tried && !!wrong.env) || undefined}
                  value={env}
                  onChange={({ currentTarget }) => setEnv(currentTarget.value)}
                />
              </Field>
            </>
          )}
          {was && <Facts users={users} id={was.id} at={was.updated_at ?? ""} />}
        </>
      )}
    </Form>
  );
}
