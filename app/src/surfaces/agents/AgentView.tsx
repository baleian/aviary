import {
  useInfiniteQuery,
  useQuery,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { MessageSquarePlus, Pencil, X, ChevronRight } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Button } from "../../ui/Button.tsx";
import { Segmented } from "../../ui/Segmented.tsx";
import { stateOf, sessionTitle, stateLabels } from "../overview/counts.ts";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { actsIn, editsIn } from "../../shell/roles.ts";
import { CopyButton } from "../../ui/CopyButton.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { Mark } from "../../ui/Mark.tsx";
import sheet from "../../ui/sheet.module.css";
import { amount, dayAndTime } from "../../ui/when.ts";
import { sessionsQuery, type Which } from "../chat/queries.ts";
import { providersQuery } from "../space/queries.ts";
import registry from "../space/Registry.module.css";
import styles from "./AgentView.module.css";
import { agentQuery } from "./queries.ts";
import { useWorkload, tokenDetails } from "./workload.ts";
import {
  PeriodPicker,
  WorkloadError,
  WorkloadSummary,
} from "./WorkloadSummary.tsx";

// An agent of a space: what it is, what runs it, and how to call it over
// A2A from outside the app. Its provider and its MCP servers lead to what
// the space has registered of them. From here a chat with it begins, and
// the space's editors change it.
export function AgentView() {
  const { space, agent: id } = useParams({
    from: "/window/s/$space/agents/$agent",
  });
  const api = useApi();
  const me = useMe();
  const found = useSpace();
  const navigate = useNavigate();
  const agent = useSuspenseQuery(agentQuery(api, id)).data.value;
  // The provider's name, once the space's are read.
  const provider = useQuery(providersQuery(api, space)).data?.find(
    (other) => other.id === agent.provider,
  );
  const address = api.agentAddress(agent.id);
  const signedIn = me.kind === "person";
  const [messageId] = useState(() => crypto.randomUUID?.());
  const command = curl(address, signedIn, messageId);
  const workload = useWorkload(space);
  const stats = workload.byAgent.get(id);
  const open = stats?.open ?? agent.open_sessions ?? 0;
  return (
    <section
      className={`${sheet.sheet} ${registry.one}`}
      aria-label={agent.name}
    >
      <header className={registry.head}>
        <Mark name={agent.name} />
        <h2 title={agent.name}>{agent.name}</h2>
        <span className={registry.tools}>
          <Link
            to="/s/$space/chat/new"
            params={{ space }}
            state={{ agent: agent.id }}
            className={registry.new}
          >
            <Icon glyph={MessageSquarePlus} />
            New chat
          </Link>
          {found && editsIn(me, found) && (
            <IconButton
              label="Change"
              glyph={Pencil}
              onClick={() =>
                void navigate({
                  to: "/s/$space/agents/$agent/edit",
                  params: { space, agent: agent.id },
                })
              }
            />
          )}
          <IconButton
            label="Close"
            glyph={X}
            onClick={() =>
              void navigate({ to: "/s/$space/agents", params: { space } })
            }
          />
        </span>
      </header>
      <div key={agent.id} className={registry.fields}>
        {agent.description && (
          <p className={styles.does}>{agent.description}</p>
        )}
        <dl className={styles.facts}>
          <dt>Harness</dt>
          <dd>{agent.harness}</dd>
          <dt>Model</dt>
          <dd>
            {agent.model}
            {provider && (
              <>
                {" · "}
                <Link
                  to="/s/$space/manage/providers/$provider"
                  params={{ space, provider: provider.id }}
                  state={{ fromApp: true }}
                >
                  {provider.name}
                </Link>
              </>
            )}
          </dd>
          <dt>MCP servers</dt>
          <dd>
            {agent.mcp_servers?.length
              ? agent.mcp_servers.map((server, nth) => (
                  <span key={server}>
                    {nth > 0 && ", "}
                    <Link
                      to="/s/$space/manage/mcp-servers/$server"
                      params={{ space, server }}
                      state={{ fromApp: true }}
                    >
                      {agent.mcp_server_names?.[nth] ?? server}
                    </Link>
                  </span>
                ))
              : "None"}
          </dd>
          <dt>A2UI</dt>
          <dd>{agent.a2ui ? "On" : "Off"}</dd>
          <dt>Sessions</dt>
          <dd>{open === 0 ? "None open" : `${open} open`}</dd>
          {agent.usage?.total_tokens !== undefined && (
            <>
              <dt title="Across all retained sessions">Total tokens</dt>
              <dd>{amount(agent.usage.total_tokens)}</dd>
            </>
          )}
          {stats?.last_active_at && (
            <>
              <dt>Last active</dt>
              <dd>{dayAndTime(stats.last_active_at)}</dd>
            </>
          )}
          <dt>Changed</dt>
          <dd>{dayAndTime(agent.updated_at)}</dd>
        </dl>
        <section className={styles.usage} aria-label="Agent workload">
          <header>
            <h3>Workload</h3>
            <PeriodPicker workload={workload} />
          </header>
          <WorkloadError workload={workload} />
          <WorkloadSummary period={stats?.period} />
          {stats && (
            <small>
              {workload.interval} · {tokenDetails(stats.period)}
            </small>
          )}
        </section>
        <AgentSessions agent={id} space={space} />
        {agent.instructions && (
          <Part name="Instructions">
            <pre className={styles.instructions}>{agent.instructions}</pre>
          </Part>
        )}
        <Part name="A2A address" copies={address}>
          <pre className={styles.code}>{address}</pre>
        </Part>
        <Part
          name="curl"
          copies={command}
          note={signedIn ? "TOKEN is your sign-in token" : undefined}
        >
          <p className={styles.does}>
            Retry with the same command and identity. Use a new messageId for a
            new message.
          </p>
          <pre className={styles.code}>{command}</pre>
        </Part>
        <Part
          name="Python"
          copies={python(address, signedIn)}
          note="pip install a2a-sdk httpx"
        >
          <pre className={styles.code}>{python(address, signedIn)}</pre>
        </Part>
      </div>
    </section>
  );
}

const scopes = [
  { value: "both", name: "All" },
  { value: "open", name: "Open" },
  { value: "ended", name: "Ended" },
] as const;

// Include all callers of this agent. The space query supports the same
// cursors and live session updates as the chat sidebar, without its filters.
function AgentSessions({ agent, space }: { agent: string; space: string }) {
  const me = useMe();
  const [scope, setScope] = useState<Which>("both");
  const read = useInfiniteQuery(
    sessionsQuery(useApi(), space, false, [agent], scope),
  );
  const sessions = read.data?.pages.flatMap((page) => page.sessions) ?? [];
  return (
    <section className={styles.history} aria-label="Agent sessions">
      <header>
        <h3>Session history</h3>
        <Segmented
          label="Show sessions"
          choices={scopes}
          value={scope}
          small
          onChange={setScope}
        />
      </header>
      <div key={scope} className={styles.sessions}>
        {read.isPending && <p role="status">Loading sessions…</p>}
        {read.isSuccess && !sessions.length && (
          <p>
            {scope === "both" ? "No sessions yet." : `No ${scope} sessions.`}
          </p>
        )}
        {sessions.map((session) => {
          const state = stateOf(session, actsIn(me, session));
          const turns = session.last_turn?.seq ?? 0;
          const tokens = session.usage?.total_tokens;
          return (
            <Link
              key={session.id}
              to="/s/$space/chat/$session"
              params={{ space, session: session.id }}
              title={session.id}
            >
              <span className={styles.sessionName}>
                <b>{sessionTitle(session)}</b>
                <small>
                  {session.owner?.name && `${session.owner.name} · `}
                  {turns} {turns === 1 ? "turn" : "turns"}
                  {tokens !== undefined && ` · ${amount(tokens)} tokens`}
                </small>
              </span>
              <span className={styles.sessionInfo}>
                <span data-state={state}>{stateLabels[state]}</span>
                <small>{dayAndTime(session.active_at)}</small>
              </span>
              <Icon glyph={ChevronRight} size={14} />
            </Link>
          );
        })}
        {read.isError && (
          <p role="alert">
            Could not load sessions.{" "}
            <Button
              onClick={() =>
                void (read.isFetchNextPageError
                  ? read.fetchNextPage()
                  : read.refetch())
              }
            >
              Try again
            </Button>
          </p>
        )}
        {read.hasNextPage && !read.isError && (
          <Button
            tone="quiet"
            disabled={read.isFetching}
            onClick={() => void read.fetchNextPage()}
          >
            {read.isFetchingNextPage ? "Loading…" : "Load more sessions"}
          </Button>
        )}
      </div>
    </section>
  );
}

// A part of what there is to know of an agent, under its name. What it
// copies is copied by the button at the end of its name.
function Part({
  name,
  note,
  copies,
  children,
}: {
  name: string;
  note?: string;
  copies?: string;
  children: ReactNode;
}) {
  return (
    <section className={styles.part} aria-label={name}>
      <header>
        <h3>{name}</h3>
        {note && <span>{note}</span>}
        {copies !== undefined && <CopyButton text={copies} what={name} />}
      </header>
      {children}
    </section>
  );
}

// The command that sends the agent a message.
function curl(address: string, signedIn: boolean, messageId?: string): string {
  const id = messageId ?? `'"\${MESSAGE_ID:?Set MESSAGE_ID first}"'`;
  return [
    `curl -X POST ${address}/message:send \\`,
    "  -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' \\",
    ...(signedIn ? ['  -H "Authorization: Bearer $TOKEN" \\'] : []),
    `  -d '{"message": {"messageId": "${id}", "role": "ROLE_USER", "parts": [{"text": "Hello"}]}}'`,
  ].join("\n");
}

// A program that sends the agent a message with the A2A SDK.
function python(address: string, signedIn: boolean): string {
  const client = signedIn
    ? 'httpx.AsyncClient(timeout=None, headers={"Authorization": f"Bearer {TOKEN}"})'
    : "httpx.AsyncClient(timeout=None)";
  return [
    "import asyncio, httpx",
    "from a2a.client import ClientConfig, create_client",
    "from a2a.helpers import get_stream_response_text, new_text_message",
    "from a2a.types import Role, SendMessageRequest",
    "",
    "async def main():",
    `    config = ClientConfig(httpx_client=${client})`,
    `    async with await create_client("${address}", config) as agent:`,
    '        message = new_text_message("Hello", role=Role.ROLE_USER)',
    "        async for event in agent.send_message(SendMessageRequest(message=message)):",
    '            print(get_stream_response_text(event), end="", flush=True)',
    "",
    "asyncio.run(main())",
  ].join("\n");
}
