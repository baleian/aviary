import { useLayoutEffect, useRef } from "react";
import { Icon } from "../../ui/Icon.tsx";
import { useArrangement } from "./arrangement.ts";
import styles from "./Workspace.module.css";

// These buttons select one live panel. Its siblings stay mounted in
// their own portal hosts while the workspace has room for only one.
export function PanelTabs({
  names,
  active,
  onSelect,
}: {
  names: string[];
  active: string;
  onSelect: (name: string) => void;
}) {
  const { titles, icons, compact, focusPanel } = useArrangement();
  const nav = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const bar = nav.current!;
    const tab = bar.querySelector<HTMLElement>('[aria-pressed="true"]');
    if (!tab) return;
    const parent = bar.getBoundingClientRect(),
      box = tab.getBoundingClientRect();
    if (box.left < parent.left) bar.scrollLeft -= parent.left - box.left + 8;
    if (box.right > parent.right)
      bar.scrollLeft += box.right - parent.right + 8;
  }, [active, names]);
  return (
    <nav
      ref={nav}
      aria-label={compact ? "Session panels" : "Grouped panels"}
      className={styles.tabs}
      data-count={names.length}
    >
      {names.map((name, index) => (
        <button
          key={name}
          type="button"
          title={titles[name]}
          aria-label={titles[name]}
          aria-pressed={name === active}
          onClick={(event) =>
            event.detail === 0 ? onSelect(name) : focusPanel(name)
          }
          onKeyDown={(event) => {
            if (event.altKey || event.metaKey || event.ctrlKey) return;
            const next =
              event.key === "ArrowLeft"
                ? (index + names.length - 1) % names.length
                : event.key === "ArrowRight"
                  ? (index + 1) % names.length
                  : event.key === "Home"
                    ? 0
                    : event.key === "End"
                      ? names.length - 1
                      : undefined;
            if (next === undefined) return;
            event.preventDefault();
            onSelect(names[next]!);
            nav.current
              ?.querySelectorAll("button")
              [next]?.focus({ preventScroll: true });
          }}
        >
          <Icon glyph={icons[name]!} size={14} />
          <span>{titles[name]}</span>
        </button>
      ))}
    </nav>
  );
}
