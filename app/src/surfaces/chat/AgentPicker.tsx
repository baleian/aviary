import { Combobox } from "@base-ui/react/combobox";
import { Check, ChevronDown, Search } from "lucide-react";
import type { Agent } from "../../client/api.ts";
import { Icon } from "../../ui/Icon.tsx";
import { finds } from "../../ui/lists.ts";
import { Mark } from "../../ui/Mark.tsx";
import menu from "../../ui/menu.module.css";
import styles from "./AgentPicker.module.css";

// Chooses the agent of a new chat among the space's, which it finds by
// name, purpose, runtime or connected tools.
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
      autoHighlight
      items={agents}
      filter={(item, text) =>
        finds(text, [
          item.name,
          item.description,
          item.harness,
          item.model,
          ...(item.mcp_server_names ?? []),
        ])
      }
      value={agent}
      onValueChange={(chosen: Agent | null) => chosen && onChange(chosen)}
      itemToStringLabel={(item: Agent) => item.name}
      itemToStringValue={(item: Agent) => item.id}
      isItemEqualToValue={(item: Agent, value: Agent) => item.id === value.id}
    >
      <Combobox.Trigger
        className={styles.trigger}
        aria-label="Agent"
        aria-description={agent.name}
      >
        <Mark large name={agent.name} />
        <span className={styles.identity}>
          <span>
            <span className={styles.name}>{agent.name}</span>
            <Icon glyph={ChevronDown} />
          </span>
          {agent.description && (
            <span className={styles.purpose}>{agent.description}</span>
          )}
        </span>
      </Combobox.Trigger>
      <Combobox.Portal>
        <Combobox.Positioner align="start" sideOffset={6}>
          <Combobox.Popup className={`${menu.popup} ${styles.popup}`}>
            <label className={styles.find}>
              <Icon glyph={Search} />
              <Combobox.Input
                aria-label="Find an agent by name, description, model or MCP server"
                placeholder="Find an agent"
              />
            </label>
            <Combobox.Empty className={styles.none}>
              No matching agents
            </Combobox.Empty>
            <Combobox.List className={styles.list}>
              {(item: Agent) => (
                <Combobox.Item
                  key={item.id}
                  value={item}
                  title={`${item.name} · ${item.harness} · ${item.model}`}
                  className={styles.item}
                >
                  <Mark name={item.name} />
                  <span className={styles.about}>
                    <span className={styles.summary}>
                      <span className={styles.name}>{item.name}</span>
                      <span className={styles.runs}>
                        {item.harness} · {item.model}
                      </span>
                    </span>
                    {item.description && (
                      <span className={styles.description}>
                        {item.description}
                      </span>
                    )}
                  </span>
                  <span className={styles.checked}>
                    <Combobox.ItemIndicator>
                      <Icon glyph={Check} />
                    </Combobox.ItemIndicator>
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
