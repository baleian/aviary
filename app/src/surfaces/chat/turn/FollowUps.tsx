import { useQueryClient } from "@tanstack/react-query";
import { CornerDownRight } from "lucide-react";
import { memo, useMemo } from "react";
import type { Work } from "../../../client/api.ts";
import { useApi, useMe } from "../../../shell/queries.ts";
import { isMe } from "../../../shell/roles.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { dayAndTime, lasted, when } from "../../../ui/when.ts";
import {
  type FollowUps as Kept,
  keepEarlier,
  useWorkEvents,
} from "../background.ts";
import { Earlier } from "../Earlier.tsx";
import { useNear } from "../files/shown.ts";
import { WorkState } from "../WorkState.tsx";
import { blocks, lastSaid } from "./blocks.ts";
import { CopyAnswer } from "./CopyAnswer.tsx";
import styles from "./FollowUps.module.css";
import { Transcript } from "./Transcript.tsx";
import { Working } from "./Working.tsx";
import turnStyles from "./TurnView.module.css";

// The responses that the agent began by itself after the turn, such as when
// work that the turn left running has ended.
export function FollowUps({
  session,
  turn,
  all: { works, earlier },
}: {
  session: string;
  turn: string;
  all: Kept;
}) {
  const api = useApi();
  const client = useQueryClient();
  const readEarlier = async () => {
    const before = works[0]!.id;
    const read = await api.followUps(session, turn, before);
    keepEarlier(client, session, turn, before, {
      works: read.follow_ups,
      earlier: !!read.earlier,
    });
  };
  return (
    <>
      {earlier && <Earlier what="follow-ups" onRead={readEarlier} />}
      {works.map((work) => (
        <FollowUp key={work.id} session={session} work={work} />
      ))}
    </>
  );
}

// How many events of a follow-up are read without the person asking, which
// is all of any but the longest.
const enough = 2000;

const FollowUp = memo(function FollowUp({
  session,
  work,
}: {
  session: string;
  work: Work;
}) {
  const me = useMe();
  // What the turns had no room for is read as the person comes to it: a few
  // screens before, so that it does not come between what they read.
  const [seen, near] = useNear(3000);
  const { read, error, retry, earlier, whole } = useWorkEvents(
    session,
    work,
    near,
  );
  const answer = useMemo(() => {
    const items = read?.stretches.at(-1)?.turn.items ?? [];
    return lastSaid(blocks(items, false, new Set()));
  }, [read?.stretches]);
  const by = work.cancel?.by;
  const long = (read?.events.length ?? 0) >= enough;
  return (
    <article ref={seen} className={styles.followUp} aria-label="Follow-up">
      <p className={styles.head}>
        <Icon glyph={CornerDownRight} size={14} />
        <b>Follow-up</b>
        <time dateTime={work.started_at} title={dayAndTime(work.started_at)}>
          {when(work.started_at)}
        </time>
        {work.ended_at && work.state !== "unknown" && (
          <span>{lasted(work.started_at, work.ended_at)}</span>
        )}
        {work.ended_at && answer && <CopyAnswer answer={answer} />}
      </p>
      {read?.earlier && (near || long) && (
        <Earlier
          // Each page is read once the one after it was.
          key={read.first}
          what="steps"
          onRead={earlier}
          automatic={!long}
        />
      )}
      {read && (
        <Transcript work={work} stretches={read.stretches} onWhole={whole} />
      )}
      <div className={turnStyles.answer}>
        {error && (
          <p className={turnStyles.state} role="alert">
            Could not load the follow-up
            <button type="button" onClick={retry}>
              Retry
            </button>
          </p>
        )}
        {!work.ended_at ? (
          <p className={turnStyles.state}>
            {work.cancel ? (
              <WorkState work={work} />
            ) : (
              <Working from={work.started_at} />
            )}
          </p>
        ) : work.stop_reason === "cancelled" ? (
          <p className={turnStyles.state}>
            Stopped{by && !isMe(me, by) && ` by ${by.name ?? by.subject}`}
          </p>
        ) : work.state === "unknown" ? (
          <p className={turnStyles.state}>Outcome unknown</p>
        ) : !read ? (
          !error && (
            <p className={turnStyles.state} role="status">
              Loading…
            </p>
          )
        ) : null}
      </div>
    </article>
  );
});
