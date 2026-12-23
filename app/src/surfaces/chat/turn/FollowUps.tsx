import { memo, useMemo, useState } from "react";
import type { Turn, Work } from "../../../client/api.ts";
import { useApi, useMe } from "../../../shell/queries.ts";
import { isMe } from "../../../shell/roles.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { dayAndTime, lasted, when } from "../../../ui/when.ts";
import { useWorkEvents, withResponse } from "../background.ts";
import { Earlier } from "../Earlier.tsx";
import { useNear } from "../files/shown.ts";
import { WorkState } from "../WorkState.tsx";
import { blocks, lastSaid } from "./blocks.ts";
import { CopyAnswer } from "./CopyAnswer.tsx";
import styles from "./FollowUps.module.css";
import { Transcript } from "./Transcript.tsx";
import turnStyles from "./TurnView.module.css";

// The responses to a turn that the window has, in order, and whether there
// are some before them.
interface Kept {
  works: readonly Work[];
  earlier: boolean;
}

// What the window has with those that the turn was read with, which are the
// last ones.
function withRead(kept: Kept, turn: Turn): Kept {
  const read = turn.follow_ups ?? [];
  if (read.every((work) => kept.works.includes(work))) return kept;
  const first = read[0]!.id;
  const before = kept.works.filter((work) => work.id < first);
  const earlier = !!turn.earlier_follow_ups;
  // More may have come since than a turn is read with.
  const apart = earlier && before.length === kept.works.length;
  return before.length === 0 || apart
    ? { works: read, earlier }
    : { works: [...before, ...read], earlier: kept.earlier };
}

// The responses that the agent began by itself after the turn, such as when
// work that the turn left running has ended. told has those of the session
// that its stream told of.
export function FollowUps({
  session,
  turn,
  told,
}: {
  session: string;
  turn: Turn;
  told: readonly Work[];
}) {
  const api = useApi();
  const [had, keep] = useState<Kept>(() => ({
    works: turn.follow_ups ?? [],
    earlier: !!turn.earlier_follow_ups,
  }));
  const kept = withRead(had, turn);
  if (kept !== had) keep(kept);
  const works = useMemo(
    () =>
      told
        .filter((work) => work.turn_id === turn.id)
        .reduce(withResponse, kept.works),
    [kept, told, turn.id],
  );
  const earlier = async () => {
    const page = await api.followUps(session, turn.id, works[0]!.id);
    keep((now) => ({
      works: [
        ...page.follow_ups.filter((work) => work.id < now.works[0]!.id),
        ...now.works,
      ],
      earlier: !!page.earlier,
    }));
  };
  return (
    <>
      {kept.earlier && <Earlier what="follow-ups" onRead={earlier} />}
      {works.map((work) => (
        <FollowUp key={work.id} session={session} work={work} />
      ))}
    </>
  );
}

const FollowUp = memo(function FollowUp({
  session,
  work,
}: {
  session: string;
  work: Work;
}) {
  const me = useMe();
  // What the turns had no room for is read as the person comes to it.
  const [seen, near] = useNear();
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
  return (
    <article ref={seen} className={styles.followUp} aria-label="Follow-up">
      <p className={styles.head}>
        Follow-up
        <time dateTime={work.started_at} title={dayAndTime(work.started_at)}>
          {when(work.started_at)}
        </time>
      </p>
      {read?.earlier && <Earlier what="steps" onRead={earlier} />}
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
              <>
                <Dot state="running" />
                Working
              </>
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
        ) : (
          <p className={turnStyles.foot}>
            {lasted(work.started_at, work.ended_at)}
            {answer && <CopyAnswer answer={answer} />}
          </p>
        )}
      </div>
    </article>
  );
});
