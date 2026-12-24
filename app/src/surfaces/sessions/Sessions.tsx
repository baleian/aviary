import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { Heading } from "../../shell/Heading.tsx";
import page from "../../shell/Page.module.css";
import { useApi, useMe } from "../../shell/queries.ts";
import { Wire } from "../../ui/Wire.tsx";
import { Button } from "../../ui/Button.tsx";
import { Find } from "../../ui/Find.tsx";
import { useSeen } from "../../ui/seen.ts";
import { Segmented } from "../../ui/Segmented.tsx";
import table from "../../ui/Table.module.css";
import { agentsQuery } from "../agents/queries.ts";
import { AgentFilter } from "../chat/AgentFilter.tsx";
import { countsQuery, listedSessions, sessionsQuery } from "../chat/queries.ts";
import { useEnding } from "../chat/useEnding.tsx";
import { Picked } from "./Picked.tsx";
import { usePicking } from "./picking.ts";
import { criteria, type SessionsSearch, type View, views } from "./search.ts";
import { Queue } from "./Queue.tsx";
import { SessionTable } from "./SessionTable.tsx";
import styles from "./Picked.module.css";

// All the sessions of the space, whoever opened them and with whatever
// client, in a table that the address narrows: so a view of them can be
// linked to, and is there again on the way back from a session.
export function Sessions() {
  const { space } = useParams({ from: "/window/s/$space/sessions" });
  const search = useSearch({ from: "/window/s/$space/sessions" });
  const navigate = useNavigate();
  const api = useApi();
  const me = useMe();
  const anyone = me.kind === "anyone";
  const { ask, question } = useEnding(space);
  const agents = useQuery(agentsQuery(api, space));
  const names = new Map(agents.data?.map((agent) => [agent.id, agent.name]));
  const { view = "open", agent: chosen = [], mine = false, order } = search;
  const narrow = (changed: Partial<SessionsSearch>) =>
    navigate({
      to: "/s/$space/sessions",
      params: { space },
      search: { ...search, ...changed },
      replace: true,
    });
  const [text, setText] = useSought(search.q ?? "", (q) => narrow({ q }));
  const { which, filters } = criteria(search);
  const sessions = useInfiniteQuery(
    sessionsQuery(api, space, mine, chosen, which, filters),
  );
  const counts = useQuery(countsQuery(api, space, mine, chosen));
  const listed = listedSessions(sessions.data);
  const older = useSeen(() => {
    if (!sessions.isFetchingNextPage) void sessions.fetchNextPage();
  });
  const picking = usePicking(space, listed);
  // Those that wait for the person are there to be answered, and those that
  // have ended cannot be ended.
  const ends = view !== "needs" && view !== "ended";
  const picks = ends && picking.on ? picking : undefined;
  const narrowed = !!search.q || view !== "open" || chosen.length > 0 || mine;
  const more = (sessions.hasNextPage || sessions.isError) && (
    <p className={table.note}>
      {sessions.isError && "Could not load the sessions."}
      <Button
        // Seen anew after each page, in case it is still in view.
        key={sessions.data?.pages.length}
        ref={sessions.isError ? undefined : older}
        tone="quiet"
        small
        disabled={sessions.isFetching}
        onClick={() =>
          sessions.isRefetchError
            ? sessions.refetch()
            : sessions.fetchNextPage()
        }
      >
        {sessions.isError ? "Try again" : "Show more"}
      </Button>
    </p>
  );
  return (
    <section className={page.page} aria-label="Sessions">
      <Heading
        title="Sessions"
        tools={
          <>
            <AgentFilter
              agents={agents.data ?? []}
              chosen={chosen}
              onChange={(agent) => narrow({ agent })}
            />
            {me.kind === "person" && (
              <Segmented
                label="Whose sessions"
                value={mine ? "mine" : "all"}
                choices={[
                  { value: "all", name: "Everyone" },
                  { value: "mine", name: "Mine" },
                ]}
                onChange={(whose) =>
                  narrow({ mine: whose === "mine" || undefined })
                }
              />
            )}
            {ends && (
              <Button onClick={picks ? picking.stop : picking.start}>
                {picks ? "Done" : "Select"}
              </Button>
            )}
          </>
        }
      />
      <div className={page.toolbar}>
        <Find
          label="Find a session"
          placeholder={
            anyone ? "Title, agent or ID" : "Title, agent, owner or ID"
          }
          value={text}
          onChange={setText}
        />
        <Segmented
          plain
          label="Session status"
          value={view}
          choices={views.map((choice) => ({
            ...choice,
            count: countOf(choice.value, counts.data),
          }))}
          onChange={(view) => narrow({ view })}
        />
      </div>
      <div className={`${page.scroll} ${picks ? styles.under : ""}`}>
        {listed.length > 0 && view === "needs" ? (
          <Queue space={space} sessions={listed} names={names} onAsk={ask}>
            {more}
          </Queue>
        ) : listed.length > 0 ? (
          <SessionTable
            space={space}
            sessions={listed}
            names={names}
            order={order}
            onOrder={(order) => narrow({ order })}
            onAsk={ask}
            picking={picks}
          >
            {more}
          </SessionTable>
        ) : (
          <div className={page.none} role="status">
            {sessions.isPending ? (
              <p>Loading the sessions</p>
            ) : sessions.isError ? (
              <>
                <h2>Could not load the sessions</h2>
                <p>{sessions.error.message}</p>
                <Button onClick={() => sessions.refetch()}>Try again</Button>
              </>
            ) : narrowed ? (
              <>
                <h2>No matching sessions</h2>
                <Button
                  onClick={() => {
                    setText("");
                    void navigate({
                      to: "/s/$space/sessions",
                      params: { space },
                      replace: true,
                    });
                  }}
                >
                  Clear filters
                </Button>
              </>
            ) : (
              <>
                <Wire />
                <h2>No open sessions</h2>
                <p>A chat or an A2A client opens one with its first message.</p>
              </>
            )}
          </div>
        )}
      </div>
      {picks && <Picked picking={picks} />}
      {question}
    </section>
  );
}

// How many sessions a view has, where the server counts them.
function countOf(
  view: View,
  counts?: Awaited<ReturnType<ReturnType<typeof useApi>["sessionCounts"]>>,
) {
  if (!counts || view === "ended") return undefined;
  return view === "needs" ? counts.needs_response : counts[view];
}

// What is written to find by, which is sought once the person pauses. An
// address that says otherwise, as on the way back, has the last word.
function useSought(sought: string, seek: (q: string | undefined) => void) {
  const [text, setText] = useState(sought);
  const [known, setKnown] = useState(sought);
  if (known !== sought) {
    setKnown(sought);
    if (text.trim() !== sought) setText(sought);
  }
  useEffect(() => {
    const q = text.trim();
    if (q === sought) return;
    const timer = setTimeout(() => seek(q || undefined), 200);
    return () => clearTimeout(timer);
  });
  return [text, setText] as const;
}
