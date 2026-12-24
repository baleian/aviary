import { Popover } from "@base-ui/react/popover";
import { ListFilter, X } from "lucide-react";
import type { Agent } from "../../client/api.ts";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import menu from "../../ui/menu.module.css";
import { Segmented } from "../../ui/Segmented.tsx";
import { AgentFilter } from "./AgentFilter.tsx";
import styles from "./ListFilters.module.css";

const whoses = [
  { value: "mine", name: "Mine" },
  { value: "all", name: "All" },
] as const;

const whiches = [
  { value: "open", name: "Open" },
  { value: "ended", name: "Ended" },
] as const;

// Which sessions the list has, behind one button: whose, where callers sign
// in, whether those that have ended, and of which agents. What narrows the
// list to less than the person would look for is said under the head of the
// list, where it is undone at once.
export function ListFilters({
  agents,
  chosen,
  onChoose,
  whose,
  onWhose,
  ended,
  onEnded,
}: {
  agents: Agent[];
  chosen: readonly string[];
  onChoose: (agents: string[]) => void;
  whose?: "mine" | "all";
  onWhose: (whose: "mine" | "all") => void;
  ended: boolean;
  onEnded: (ended: boolean) => void;
}) {
  const only = agents.find((agent) => agent.id === chosen[0]);
  const narrowed = [
    ended && "Ended",
    chosen.length === 1 && only ? only.name : null,
    chosen.length > 1 && `${chosen.length} agents`,
  ].filter(Boolean);
  return (
    <>
      <Popover.Root>
        <Popover.Trigger
          render={
            <IconButton
              label="Filter sessions"
              glyph={ListFilter}
              aria-describedby={narrowed.length > 0 ? "narrowed" : undefined}
            />
          }
        />
        <Popover.Portal>
          <Popover.Positioner align="end" sideOffset={6}>
            <Popover.Popup
              className={`${menu.popup} ${styles.filters}`}
              aria-label="Filter sessions"
            >
              {whose && (
                <div>
                  <span>Whose</span>
                  <Segmented
                    label="Whose sessions"
                    value={whose}
                    choices={whoses}
                    onChange={onWhose}
                  />
                </div>
              )}
              <div>
                <span>Which</span>
                <Segmented
                  label="Which sessions"
                  value={ended ? "ended" : "open"}
                  choices={whiches}
                  onChange={(which) => onEnded(which === "ended")}
                />
              </div>
              <div>
                <span>Agents</span>
                <AgentFilter
                  agents={agents}
                  chosen={chosen}
                  onChange={onChoose}
                />
              </div>
            </Popover.Popup>
          </Popover.Positioner>
        </Popover.Portal>
      </Popover.Root>
      {narrowed.length > 0 && (
        <span className={styles.narrowed} id="narrowed">
          <span>{narrowed.join(" · ")}</span>
          <button
            type="button"
            aria-label="Clear the filters"
            onClick={() => {
              onEnded(false);
              onChoose([]);
            }}
          >
            <Icon glyph={X} size={13} />
          </button>
        </span>
      )}
    </>
  );
}
