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
import { ChevronDown } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import type { Sent } from "../../client/a2a.ts";
import { type Agent, titleOf } from "../../client/api.ts";
import { Notice } from "../../shell/Notice.tsx";
import { actsIn, editsIn } from "../../shell/roles.ts";
import {
  useApi,
  useDraft,
  useMe,
  useTalk,
  useSpace,
} from "../../shell/queries.ts";
import { useSettings } from "../../shell/settings.ts";
import { ToSessions } from "../../shell/Window.tsx";
import { byName } from "../../ui/lists.ts";
import { Bird } from "../../ui/Bird.tsx";
import { Confirm } from "../../ui/Confirm.tsx";
import { Icon } from "../../ui/Icon.tsx";
import sheet from "../../ui/sheet.module.css";
import { Tooltip } from "../../ui/Tooltip.tsx";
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
// the agent that the person talked to last, offers what to ask of it, and
// has their newest sessions with the agent to go back to.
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
      <Notice title="No agents" empty>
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
      recent={
        newest.data?.pages[0]?.sessions.map(({ agent_id }) => agent_id) ?? []
      }
    />
  );
}

// How many agents wait beside the one that is chosen.
const beside = 6;

// Pin the recipient at the start of a draft. Incoming sessions may change
// the order of the list while a person is writing.
function Start({
  space,
  agents,
  mine,
  asked,
  recent,
}: {
  space: string;
  agents: Agent[];
  mine: boolean;
  asked?: string;
  // The agents of the person's newest sessions, by their IDs, the newest
  // first.
  recent: string[];
}) {
  const api = useApi();
  const talk = useTalk();
  const router = useRouter();
  const queryClient = useQueryClient();
  const draft = useDraft(`new.${space}`);
  const [chosen, setChosen] = useState(() => {
    const saved = draft.read().recipient;
    return (
      [asked, saved, recent[0]].find((id) => agents.some((a) => a.id === id)) ??
      agents[0]!.id
    );
  });
  // The agent, and those that the person talked to last or could: each has
  // its place, whichever is chosen.
  const [flock] = useState(() =>
    [...new Set([chosen, ...recent, ...agents.map(({ id }) => id)])].slice(
      0,
      beside + 1,
    ),
  );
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
    else fly(() => turnTo(next));
  };
  // What the person wrote goes with them. An example goes with its agent.
  const turnTo = (next: Agent) => {
    if (agent.examples?.includes(draft.read().text))
      draft.update((now) => ({ ...now, text: "" }));
    setChosen(next.id);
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
    <section className={`${sheet.sheet} ${styles.sheet}`} aria-label="New chat">
      <span className={styles.back}>
        <ToSessions />
      </span>
      <div className={styles.new}>
        <h1 className={styles.asks}>
          What should{" "}
          <AgentPicker agents={agents} agent={agent} onChange={choose} /> work
          on?
        </h1>
        {agent.description && (
          <p className={styles.purpose}>{agent.description}</p>
        )}
        <div className={styles.flock}>
          <span
            className={styles.chosen}
            style={{ viewTransitionName: `bird-${agent.id}` }}
          >
            <Bird name={agent.name} size={104} />
          </span>
          {flock.length > 1 && (
            <span
              role="group"
              className={styles.others}
              aria-label="Other agents"
            >
              {flock.map((id) => {
                const other = agents.find((one) => one.id === id);
                return (
                  other &&
                  id !== agent.id && (
                    <Tooltip key={id} label={other.name} side="top">
                      <button
                        type="button"
                        className={styles.other}
                        style={{ viewTransitionName: `bird-${id}` }}
                        onClick={() => choose(other)}
                      >
                        <Bird name={other.name} size={46} />
                      </button>
                    </Tooltip>
                  )
                );
              })}
            </span>
          )}
        </div>
        <Composer
          key={agent.id}
          draft={draft}
          recipient={agent.id}
          agent={agent.name}
          hint="Describe a task, paste an error or drop a file"
          rows={3}
          onSend={send}
          onAttachedChange={setAttached}
          onAttach={(file) => api.upload(agent.id, file)}
          lead={<Environment agent={agent} space={space} />}
          offers={agent.examples}
        />
        <Recent space={space} agent={agent} mine={mine} />
        <Confirm
          open={!!pending}
          onClose={() => request(undefined)}
          title="Switch agents and remove attachments?"
          action="Switch agent"
          failed="Could not switch agents"
          onConfirm={async () => {
            if (pending) turnTo(pending);
          }}
        >
          Files are uploaded for {agent.name}. Your text will stay, but you'll
          need to attach the files again for {pending?.name}.
        </Confirm>
      </div>
    </section>
  );
}

// Lets what the page shows change its place in one move, where the browser
// can and the person does not mind.
function fly(change: () => void) {
  if (
    !document.startViewTransition ||
    matchMedia("(prefers-reduced-motion: reduce)").matches
  )
    return change();
  document.startViewTransition(() => flushSync(change));
}

// What the first message runs on, as the agent is configured.
function Environment({ agent, space }: { agent: Agent; space: string }) {
  const servers = agent.mcp_server_names ?? [];
  return (
    <Popover.Root>
      <Popover.Trigger
        className={styles.environment}
        aria-label="Agent configuration"
      >
        <span>
          {agent.harness} · {agent.model}
        </span>
        <Icon glyph={ChevronDown} size={14} />
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Positioner align="start" sideOffset={8}>
          <Popover.Popup className={styles.config}>
            <Popover.Title>{agent.name}</Popover.Title>
            <dl>
              <dt>Harness</dt>
              <dd>{agent.harness}</dd>
              <dt>Model</dt>
              <dd>{agent.model}</dd>
              <dt>MCP servers</dt>
              <dd>{servers.join(", ") || "None"}</dd>
            </dl>
            <Link
              to="/s/$space/agents/$agent"
              params={{ space, agent: agent.id }}
            >
              View agent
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
  // The person left off in none that another agent opened.
  const sessions = (recent.data ?? []).filter(
    ({ parent_session }) => !parent_session,
  );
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
      <h2>Pick up where you left off</h2>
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
          <time dateTime={session.active_at}>
            {dayAndTime(session.active_at)}
          </time>
        </Link>
      ))}
    </section>
  );
}
