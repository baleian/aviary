import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import {
  Link,
  useNavigate,
  useParams,
  useRouterState,
} from "@tanstack/react-router";
import { useState } from "react";
import type { Sent } from "../../client/a2a.ts";
import { type Agent, titleOf } from "../../client/api.ts";
import { Notice } from "../../shell/Notice.tsx";
import { Panel } from "../../shell/Panel.tsx";
import { editsIn } from "../../shell/roles.ts";
import {
  useApi,
  useDraft,
  useMe,
  useTalk,
  useSpace,
} from "../../shell/queries.ts";
import { useSettings } from "../../shell/settings.ts";
import { byName } from "../../ui/lists.ts";
import { Mark } from "../../ui/Mark.tsx";
import { agentsQuery } from "../agents/queries.ts";
import { AgentPicker } from "./AgentPicker.tsx";
import { Composer } from "./Composer.tsx";
import styles from "./NewChat.module.css";
import { recentQuery, sessionsQuery } from "./queries.ts";
import { SessionState } from "./SessionState.tsx";

// A new chat: the person chooses an agent of the space and writes to it,
// and the message opens a session, which is named after it. It begins with
// the agent that the person talked to last, and has their newest sessions
// with the agent to go back to.
export function NewChat() {
  const { space } = useParams({ from: "/window/s/$space/chat/new" });
  const api = useApi();
  const talk = useTalk();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const me = useMe();
  const found = useSpace();
  const signedIn = me.kind === "person";
  const [settings] = useSettings();
  const mine = signedIn && settings.sessions === "mine";
  const agents = useSuspenseQuery(agentsQuery(api, space)).data.toSorted(
    byName,
  );
  const newest = useInfiniteQuery(sessionsQuery(api, space, mine)).data
    ?.pages[0]?.sessions[0];
  const [chosen, setChosen] = useState<Agent>();
  // The agent that the person came from, if they came from one.
  const asked = useRouterState({
    select: (state) => state.location.state.agent,
  });
  // What is written stays as the person chooses another agent.
  const draft = useDraft(`new.${space}`);
  const agent =
    chosen ??
    agents.find((other) => other.id === asked) ??
    agents.find((other) => other.id === newest?.agent_id) ??
    agents[0];
  if (!agent)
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

  const send = async (message: Sent) => {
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
    await navigate({
      to: "/s/$space/chat/$session",
      params: { space, session },
    });
  };

  return (
    <Panel title="New chat">
      <div className={styles.new}>
        <div className={styles.agent}>
          <Mark name={agent.name} large />
          <div>
            <b>{agent.name}</b>
            {agent.description && <p>{agent.description}</p>}
          </div>
        </div>
        <Composer
          key={agent.id}
          draft={draft}
          agent={agent.name}
          rows={3}
          onSend={send}
          onAttach={(file) => api.upload(agent.id, file)}
          lead={
            <AgentPicker agents={agents} agent={agent} onChange={setChosen} />
          }
        />
        <Recent space={space} agent={agent} mine={mine} />
      </div>
    </Panel>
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
  const sessions = useQuery(recentQuery(useApi(), agent.id, mine)).data ?? [];
  if (sessions.length === 0) return null;
  return (
    <section className={styles.recent} aria-label={`Recent with ${agent.name}`}>
      <h2>Recent with {agent.name}</h2>
      {sessions.map((session) => (
        <Link
          key={session.id}
          to="/s/$space/chat/$session"
          params={{ space, session: session.id }}
        >
          <span>{session.title || "Untitled"}</span>
          <SessionState session={session} />
        </Link>
      ))}
    </section>
  );
}
