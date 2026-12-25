import { useState } from "react";
import { Button } from "../../ui/Button.tsx";
import { Confirm } from "../../ui/Confirm.tsx";
import type { Picking } from "./picking.ts";
import styles from "./Picked.module.css";

// What is done with the sessions that the person picked, over the end of
// their list: how many they are, what ends them, how far that is and what
// came of it. Each row tells why its own did not end.
export function Picked({
  picking: { able, chosen, came, toggleAll, end },
}: {
  picking: Picking;
}) {
  const [asks, setAsks] = useState(false);
  const all = [...came.values()];
  const left = all.filter((what) => what === "ending").length;
  const ended = all.filter((what) => what === "ended").length;
  const not = all.length - left - ended;
  const many = chosen.length !== 1;
  const sessions = many ? `${chosen.length} sessions` : "session";
  const tasks = chosen.reduce(
    (sum, { background }) => sum + (background?.running ?? 0),
    0,
  );
  const result = [
    ended > 0 && `${ended} ended`,
    not > 0 && `${not} not ended`,
  ].filter(Boolean);
  return (
    <div className={styles.picked}>
      <span role="status">
        {left > 0
          ? `Ended ${all.length - left} of ${all.length}`
          : result.join(" · ") || `${chosen.length} selected`}
      </span>
      {left === 0 && able.length > 0 && (
        <span>
          <Button tone="quiet" onClick={toggleAll}>
            {chosen.length === able.length ? "Select none" : "Select all"}
          </Button>
          {chosen.length > 0 && (
            <Button tone="danger" onClick={() => setAsks(true)}>
              End {sessions}
            </Button>
          )}
        </span>
      )}
      <Confirm
        open={asks}
        onClose={() => setAsks(false)}
        title={`End ${many ? sessions : "this session"}?`}
        action={`End ${sessions}`}
        failed="Not ended"
        onConfirm={async () => void end()}
      >
        This deletes {many ? "their sandboxes" : "its sandbox"} and workspace
        files
        {tasks > 0 &&
          `, and stops ${tasks === 1 ? "the task" : `the ${tasks} tasks`} in the background`}
        . You can still read the {many ? "conversations" : "conversation"}.
      </Confirm>
    </div>
  );
}
