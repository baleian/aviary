import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import {
  Link,
  useParams,
  useRouter,
  useRouterState,
} from "@tanstack/react-router";
import { Popover } from "@base-ui/react/popover";
import {
  ArrowUpRight,
  Bird,
  ChevronDown,
  Cpu,
  MessageSquarePlus,
  Plug,
  TerminalSquare,
} from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import type { Sent } from "../../client/a2a.ts";
import { type Agent, titleOf } from "../../client/api.ts";
import { Notice } from "../../shell/Notice.tsx";
import { Panel } from "../../shell/Panel.tsx";
import { actsIn, editsIn } from "../../shell/roles.ts";
import {
  useApi,
  useDraft,
  useMe,
  useTalk,
  useSpace,
} from "../../shell/queries.ts";
import { useSettings } from "../../shell/settings.ts";
import { byName } from "../../ui/lists.ts";
import { Confirm } from "../../ui/Confirm.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { dayAndTime } from "../../ui/when.ts";
import { sessionTitle, stateOf } from "../overview/counts.ts";
import { agentsQuery } from "../agents/queries.ts";
import { AgentPicker } from "./AgentPicker.tsx";
import { Composer } from "./Composer.tsx";
import styles from "./NewChat.module.css";
import { recentQuery, sessionsQuery } from "./queries.ts";
import { StatusLabel } from "./SessionState.tsx";

// A new chat: the person chooses an agent of the space and writes to it,
// and the message opens a session, which is named after it. It begins with
// the agent that the person talked to last, and has their newest sessions
// with the agent to go back to.
export function NewChat() {
  const { space } = useParams({ from: "/window/s/$space/chat/new" });
  const api = useApi();
  const me = useMe();
  const found = useSpace();
  const signedIn = me.kind === "person";
  const [settings] = useSettings();
  const mine = signedIn && settings.sessions === "mine";
  const agents = useSuspenseQuery(agentsQuery(api, space)).data.toSorted(
    byName,
  );
  // Changing the sidebar scope should not retarget or unmount a draft.
  const newest = useInfiniteQuery(sessionsQuery(api, space, signedIn));
  const asked = useRouterState({
    select: (state) => state.location.state.agent,
  });
  if (agents.length === 0)
    return (
      <Notice title="No agents">
        {found && editsIn(me, found) ? (
          <Link to="/s/$space/agents/new" params={{ space }}>
            Create the first agent
          </Link>
        ) : (
          <p>Ask a space editor to register an agent before starting a chat.</p>
        )}
      </Notice>
    );

  if (!asked && newest.isPending) return <Notice title="Loading agents" />;
  return (
    <Start
      key={JSON.stringify([space, asked])}
      space={space}
      agents={agents}
      mine={mine}
      asked={asked}
      initial={newest.data?.pages[0]?.sessions[0]?.agent_id}
    />
  );
}

// Pin the recipient at the start of a draft. Incoming sessions may change
// the order of the list while a person is writing.
function Start({
  space,
  agents,
  mine,
  asked,
  initial,
}: {
  space: string;
  agents: Agent[];
  mine: boolean;
  asked?: string;
  initial?: string;
}) {
  const api = useApi();
  const talk = useTalk();
  const router = useRouter();
  const queryClient = useQueryClient();
  const draft = useDraft(`new.${space}`);
  const [chosen, setChosen] = useState(() => {
    const saved = draft.read().recipient;
    return (
      [asked, saved, initial].find((id) => agents.some((a) => a.id === id)) ??
      agents[0]!.id
    );
  });
  const [attached, setAttached] = useState(false);
  const [pending, request] = useState<Agent>();
  const latest = useRef<symbol | null>(null);
  useLayoutEffect(
    () => () => {
      latest.current = null;
    },
    [chosen],
  );
  const agent = agents.find((a) => a.id === chosen);
  if (!agent)
    return (
      <Notice title="Agent unavailable">
        Choose a different agent from{" "}
        <Link to="/s/$space/agents" params={{ space }}>
          Agents
        </Link>
        .
      </Notice>
    );
  const choose = (next: Agent) => {
    if (next.id === chosen) return;
    if (attached) request(next);
    else setChosen(next.id);
  };
  const send = async (message: Sent) => {
    const opening = Symbol();
    latest.current = opening;
    const path = router.history.location.pathname;
    const session = await talk.open(agent.id, message);
    // A message without a text names the session after its first file. A
    // session that keeps no title is still the session.
    void api
      .retitle(
        session,
        titleOf(message.text) || (message.files?.[0]?.name ?? ""),
      )
      .then(() => queryClient.invalidateQueries({ queryKey: ["sessions"] }))
      .then(() =>
        queryClient.invalidateQueries({ queryKey: ["session", session] }),
      )
      .catch(() => {});
    // A route change can start before this form unmounts.
    if (latest.current !== opening || router.history.location.pathname !== path)
      return;
    await router.navigate({
      to: "/s/$space/chat/$session",
      params: { space, session },
    });
  };

  return (
    <Panel
      title="New chat"
      glyph={MessageSquarePlus}
      tools={
        <Link
          className={styles.browse}
          to="/s/$space/agents"
          params={{ space }}
        >
          <Icon glyph={Bird} />
          Browse agents
        </Link>
      }
    >
      <div className={styles.new}>
        <div className={styles.agent}>
          <AgentPicker agents={agents} agent={agent} onChange={choose} />
        </div>
        <Composer
          key={agent.id}
          draft={draft}
          recipient={agent.id}
          agent={agent.name}
          rows={4}
          onSend={send}
          onAttachedChange={setAttached}
          onAttach={(file) => api.upload(agent.id, file)}
          lead={<Environment agent={agent} space={space} />}
        />
        <Recent space={space} agent={agent} mine={mine} />
        <Confirm
          open={!!pending}
          onClose={() => request(undefined)}
          title="Switch agents and remove attachments?"
          action="Switch agent"
          failed="Could not switch agents"
          onConfirm={async () => {
            if (pending) setChosen(pending.id);
          }}
        >
          Files are uploaded for {agent.name}. Your text will stay, but you'll
          need to attach the files again for {pending?.name}.
        </Confirm>
      </div>
    </Panel>
  );
}

// The first message uses the agent's configured runtime and tools.
function Environment({ agent, space }: { agent: Agent; space: string }) {
  const servers = agent.mcp_server_names ?? [];
  return (
    <Popover.Root>
      <Popover.Trigger
        className={styles.environment}
        aria-label="Agent configuration"
      >
        <Icon glyph={Cpu} size={15} />
        <span>
          {agent.harness} · {agent.model}
        </span>
        {servers.length > 0 && (
          <span className={styles.count}>
            <Icon glyph={Plug} size={14} />
            {servers.length} MCP
          </span>
        )}
        <Icon glyph={ChevronDown} size={14} />
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Positioner align="start" sideOffset={8}>
          <Popover.Popup className={styles.config}>
            <Popover.Title>{agent.name}</Popover.Title>
            <dl>
              <dt>
                <Icon glyph={TerminalSquare} size={14} />
                Harness
              </dt>
              <dd>{agent.harness}</dd>
              <dt>
                <Icon glyph={Cpu} size={14} />
                Model
              </dt>
              <dd>{agent.model}</dd>
              <dt>
                <Icon glyph={Plug} size={14} />
                MCP servers
              </dt>
              <dd>{servers.join(", ") || "None"}</dd>
            </dl>
            <Link
              to="/s/$space/agents/$agent"
              params={{ space, agent: agent.id }}
            >
              Agent details <Icon glyph={ArrowUpRight} size={14} />
            </Link>
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}

// The newest sessions with the agent, to go on with one in place of a new
// one.
function Recent({
  space,
  agent,
  mine,
}: {
  space: string;
  agent: Agent;
  mine: boolean;
}) {
  const me = useMe();
  const recent = useQuery(recentQuery(useApi(), agent.id, mine));
  const sessions = recent.data ?? [];
  if (recent.isError)
    return (
      <p className={styles.error}>
        Could not load recent sessions.{" "}
        <button type="button" onClick={() => recent.refetch()}>
          Try again
        </button>
      </p>
    );
  if (!sessions.length) return null;
  return (
    <section className={styles.recent} aria-label={`Recent with ${agent.name}`}>
      <h2>Recent with {agent.name}</h2>
      {sessions.map((session) => (
        <Link
          key={session.id}
          to="/s/$space/chat/$session"
          params={{ space, session: session.id }}
        >
          <span className={styles.title}>
            {sessionTitle(session)}
            {!mine && session.owner?.name && (
              <small>{session.owner.name}</small>
            )}
          </span>
          <StatusLabel state={stateOf(session, actsIn(me, session))} />
          <span className={styles.turns}>
            {session.last_turn?.seq ?? 0}{" "}
            {session.last_turn?.seq === 1 ? "turn" : "turns"}
          </span>
          <time dateTime={session.active_at}>
            {dayAndTime(session.active_at)}
          </time>
        </Link>
      ))}
    </section>
  );
}
