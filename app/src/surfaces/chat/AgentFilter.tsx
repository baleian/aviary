import { Combobox } from "@base-ui/react/combobox";
import { Check, ChevronsUpDown, ListFilter, Search, X } from "lucide-react";
import type { Agent } from "../../client/api.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import menu from "../../ui/menu.module.css";
import { Tooltip } from "../../ui/Tooltip.tsx";
import styles from "./AgentFilter.module.css";

// Chooses the agents whose sessions a list has, among the space's, which
// it finds by their names: any number of them, and with none chosen the
// list has the sessions of all. chosen has the IDs of those chosen. What
// is chosen is cleared at once where it is chosen, and beside how many
// are. A named one says which are chosen, for a page of its own.
export function AgentFilter({
  agents,
  chosen,
  onChange,
  named = false,
}: {
  agents: Agent[];
  chosen: readonly string[];
  onChange: (chosen: string[]) => void;
  named?: boolean;
}) {
  const only = agents.find((agent) => agent.id === chosen[0]);
  return (
    <Combobox.Root
      autoHighlight
      multiple
      items={agents}
      value={agents.filter((agent) => chosen.includes(agent.id))}
      onValueChange={(agents: Agent[]) =>
        onChange(agents.map((agent) => agent.id))
      }
      itemToStringLabel={(item: Agent) => item.name}
      isItemEqualToValue={(item: Agent, value: Agent) => item.id === value.id}
    >
      <span
        className={styles.filter}
        data-chosen={chosen.length > 0 || undefined}
        data-named={named || undefined}
      >
        <Tooltip label="Filter by agent">
          <Combobox.Trigger className={styles.trigger}>
            {named ? (
              <span>
                {chosen.length === 0
                  ? "All agents"
                  : chosen.length === 1 && only
                    ? only.name
                    : `${chosen.length} agents`}
              </span>
            ) : (
              <>
                <Icon glyph={ListFilter} size={14} />
                {/* How many are chosen, of all. */}
                {chosen.length > 0 && chosen.length}
              </>
            )}
            {named && chosen.length === 0 && (
              <Icon glyph={ChevronsUpDown} size={14} />
            )}
          </Combobox.Trigger>
        </Tooltip>
        {chosen.length > 0 && (
          <Tooltip label="Clear the filter">
            <button
              type="button"
              className={styles.clear}
              onClick={() => onChange([])}
            >
              <Icon glyph={X} size={12} />
            </button>
          </Tooltip>
        )}
      </span>
      <Combobox.Portal>
        <Combobox.Positioner align="end" sideOffset={6}>
          <Combobox.Popup className={`${menu.popup} ${menu.finding}`}>
            <div className={menu.find}>
              <Icon glyph={Search} />
              <Combobox.Input placeholder="Find an agent" />
              {chosen.length > 0 && (
                <button type="button" onClick={() => onChange([])}>
                  Clear
                </button>
              )}
            </div>
            <Combobox.Empty className={menu.none}>No such agent</Combobox.Empty>
            <Combobox.List className={menu.list}>
              {(item: Agent) => (
                <Combobox.Item key={item.id} value={item} className={menu.item}>
                  <span className={styles.check}>
                    <Combobox.ItemIndicator>
                      <Icon glyph={Check} size={12} />
                    </Combobox.ItemIndicator>
                  </span>
                  <Mark small name={item.name} />
                  <span className={styles.name}>{item.name}</span>
                </Combobox.Item>
              )}
            </Combobox.List>
          </Combobox.Popup>
        </Combobox.Positioner>
      </Combobox.Portal>
    </Combobox.Root>
  );
}
