import { useQueryClient } from "@tanstack/react-query";
import { CornerDownRight } from "lucide-react";
import { memo, useMemo } from "react";
import {
  together,
  type Turn,
  type Usage,
  type Work,
  workOf,
} from "../../../client/api.ts";
import { useApi, useMe } from "../../../shell/queries.ts";
import { isMe } from "../../../shell/roles.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { dayAndTime, lasted, when } from "../../../ui/when.ts";
import {
  type FollowUps as Kept,
  goingOn,
  keepEarlier,
  unsure,
  useWorkEvents,
} from "../background.ts";
import { Earlier } from "../Earlier.tsx";
import { Unread } from "../files/Pictured.tsx";
import { useNear } from "../files/shown.ts";
import { useKeptPurposes } from "../purposes.ts";
import { WorkState } from "../WorkState.tsx";
import { blocks, lastSaid } from "./blocks.ts";
import { CopyAnswer } from "./CopyAnswer.tsx";
import styles from "./FollowUps.module.css";
import { Foot, WentOn } from "./Foot.tsx";
import { Transcript } from "./Transcript.tsx";
import { Working } from "./Working.tsx";
import turnStyles from "./TurnView.module.css";

// The responses that the agent began by itself after the turn, such as when
// work that an earlier turn left running has ended: those that do not go on
// with the turn's answer, each with a head of its own.
export function FollowUps({
  session,
  turn,
  all,
}: {
  session: string;
  turn: Turn;
  all: Kept;
}) {
  const on = goingOn(turn, all).length;
  return (
    <>
      {on === 0 && <Before session={session} turn={turn.id} all={all} />}
      {all.works.slice(on).map((work) => (
        <FollowUp key={work.id} session={session} work={work} />
      ))}
    </>
  );
}

// The responses that go on with the answer of the turn, whose work ended
// after it: each as the next part of the answer, and what all of it took at
// the end. answer is what the agent said last in the turn itself.
export function GoesOn({
  session,
  turn,
  all,
  answer,
}: {
  session: string;
  turn: Turn;
  all: Kept;
  answer?: string;
}) {
  const works = goingOn(turn, all);
  const took = {
    from: turn.started_at!,
    usage: all.earlier
      ? undefined
      : together([turn.usage, ...works.map(({ usage }) => usage)]),
  };
  return (
    <div className={`${turnStyles.answer} ${styles.goesOn}`}>
      <Before session={session} turn={turn.id} all={all} />
      <WentOn answer={answer} at={works[0]!.started_at} />
      {works.map((work, index) => (
        <FollowUp
          key={work.id}
          session={session}
          work={work}
          part={{ ...took, next: works[index + 1]?.started_at }}
        />
      ))}
    </div>
  );
}

// Reads the responses before those that the window has.
function Before({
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
    earlier && (
      <Earlier what="follow-ups" from={works[0]!.id} onRead={readEarlier} />
    )
  );
}

// How many events of a follow-up are read without the person asking, which
// is all of any but the longest.
const enough = 2000;

// One of the responses. As a part of the turn's answer it has no head, and
// what the answer took since the turn began is under the last of the parts,
// which has none next.
const FollowUp = memo(function FollowUp({
  session,
  work,
  part,
}: {
  session: string;
  work: Work;
  part?: { from: string; usage?: Usage; next?: string };
}) {
  const me = useMe();
  // What the turns had no room for is read as the person comes to it: a few
  // screens before, so that it does not come between what they read.
  const [seen, near, come] = useNear(3000);
  const { read, error, retry, earlier } = useWorkEvents(session, work, near);
  const items = read?.stretches.at(-1)?.turn.items;
  useKeptPurposes(session, items);
  const answer = useMemo(
    () => lastSaid(blocks(items ?? [], false, new Set())),
    [items],
  );
  const by = work.cancel?.by;
  const long = (read?.events.length ?? 0) >= enough;
  return (
    <article
      ref={seen}
      className={styles.followUp}
      data-part={!!part || undefined}
      aria-label={part ? "Answer, continued" : "Follow-up"}
    >
      {!part && (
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
      )}
      {!read && !error && <Unread read={come} />}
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
        <Transcript
          work={work}
          base={workOf(session, work.id)}
          stretches={read.stretches}
        />
      )}
      <div className={turnStyles.answer}>
        {error && (
          <p className={turnStyles.state} role="alert">
            Could not load the {part ? "rest of the answer" : "follow-up"}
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
          <p className={turnStyles.state}>{unsure(work)}</p>
        ) : !read ? (
          !error && (
            <p className={turnStyles.state} role="status">
              Loading…
            </p>
          )
        ) : null}
        {part?.next ? (
          <WentOn answer={answer} at={part.next} />
        ) : (
          part &&
          work.ended_at &&
          work.state !== "unknown" && (
            <Foot
              answer={answer}
              from={part.from}
              to={work.ended_at}
              usage={part.usage}
            />
          )
        )}
      </div>
    </article>
  );
});
