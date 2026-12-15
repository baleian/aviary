import { Combobox } from "@base-ui/react/combobox";
import { ChevronDown, Search } from "lucide-react";
import type { Agent } from "../../client/api.ts";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import menu from "../../ui/menu.module.css";
import styles from "./AgentPicker.module.css";

// Chooses the agent of a new chat among the space's, which it finds by
// their names.
export function AgentPicker({
  agents,
  agent,
  onChange,
}: {
  agents: Agent[];
  agent: Agent;
  onChange: (agent: Agent) => void;
}) {
  return (
    <Combobox.Root
      items={agents}
      value={agent}
      onValueChange={(chosen: Agent | null) => chosen && onChange(chosen)}
      itemToStringLabel={(item: Agent) => item.name}
      isItemEqualToValue={(item: Agent, value: Agent) => item.id === value.id}
    >
      <Combobox.Trigger className={styles.trigger} aria-label="Agent">
        <Mark small name={agent.name} />
        <span className={styles.name}>{agent.name}</span>
        <Icon glyph={ChevronDown} size={14} />
      </Combobox.Trigger>
      <Combobox.Portal>
        <Combobox.Positioner align="start" sideOffset={6}>
          <Combobox.Popup className={`${menu.popup} ${styles.popup}`}>
            <label className={styles.find}>
              <Icon glyph={Search} />
              <Combobox.Input placeholder="Find an agent" />
            </label>
            <Combobox.Empty className={styles.none}>
              No such agent
            </Combobox.Empty>
            <Combobox.List className={styles.list}>
              {(item: Agent) => (
                <Combobox.Item
                  key={item.id}
                  value={item}
                  className={styles.item}
                >
                  <Mark small name={item.name} />
                  <span className={styles.name}>{item.name}</span>
                  <span className={styles.runs}>
                    {item.harness} · {item.model}
                  </span>
                </Combobox.Item>
              )}
            </Combobox.List>
          </Combobox.Popup>
        </Combobox.Positioner>
      </Combobox.Portal>
    </Combobox.Root>
  );
}
