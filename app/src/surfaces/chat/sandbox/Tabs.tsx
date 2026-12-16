import { ContextMenu } from "@base-ui/react/context-menu";
import { Menu } from "@base-ui/react/menu";
import { Check, ChevronDown, X } from "lucide-react";
import { useEffect, useRef } from "react";
import { Icon } from "../../../ui/Icon.tsx";
import { IconButton } from "../../../ui/IconButton.tsx";
import menu from "../../../ui/menu.module.css";
import { FileMark } from "./FileMark.tsx";
import { useOpenFile } from "./openFiles.ts";
import { nameOf } from "./paths.ts";
import styles from "./Tabs.module.css";

// The open files, a tab each: the one that shows, and what closes one. A
// file whose name another has too is told from it by its directory. The
// menu of a tab closes the others too, or all.
export function Tabs() {
  const { files, at, open, close } = useOpenFile();
  const names = files.map((file) => nameOf(file.path));
  // The tab of the file that shows stays in view: as another file shows,
  // and as the room for the tabs changes.
  const tabs = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const list = tabs.current!;
    const show = () =>
      list
        .querySelector("[data-shows]")
        ?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
    show();
    if (typeof ResizeObserver === "undefined") return;
    const watch = new ResizeObserver(show);
    watch.observe(list);
    return () => watch.disconnect();
  }, [at, files.length]);
  return (
    <>
      <div
        ref={tabs}
        className={styles.tabs}
        role="tablist"
        aria-label="Open files"
      >
        {files.map((file, index) => {
          const name = names[index]!;
          const shows = file.path === at;
          const others = files
            .filter((other) => other !== file)
            .map((other) => other.path);
          return (
            <ContextMenu.Root key={file.path}>
              <ContextMenu.Trigger
                role="none"
                className={styles.tab}
                data-shows={shows || undefined}
                onAuxClick={(event) => {
                  // The middle button closes a tab.
                  if (event.button === 1) close([file.path]);
                }}
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={shows}
                  tabIndex={shows ? 0 : -1}
                  onKeyDown={(event) => {
                    const next =
                      event.key === "ArrowRight"
                        ? (index + 1) % files.length
                        : event.key === "ArrowLeft"
                          ? (index + files.length - 1) % files.length
                          : event.key === "Home"
                            ? 0
                            : event.key === "End"
                              ? files.length - 1
                              : undefined;
                    if (next === undefined) return;
                    event.preventDefault();
                    open(files[next]!.path);
                    tabs.current
                      ?.querySelectorAll<HTMLButtonElement>('[role="tab"]')
                      [next]?.focus();
                  }}
                  title={`/home/workspace/${file.path}`}
                  onClick={() => open(file.path)}
                >
                  <FileMark name={name} />
                  {names.indexOf(name) !== names.lastIndexOf(name) && (
                    <span className={styles.where}>
                      {file.path.slice(0, -name.length)}
                    </span>
                  )}
                  <span>{name}</span>
                  {file.unsaved && (
                    <span
                      className={styles.edited}
                      role="img"
                      aria-label="Edited"
                    />
                  )}
                </button>
                <button
                  type="button"
                  className={styles.close}
                  aria-label={`Close ${name}`}
                  onClick={() => close([file.path])}
                >
                  <Icon glyph={X} size={14} />
                </button>
              </ContextMenu.Trigger>
              <ContextMenu.Portal>
                <ContextMenu.Positioner>
                  <ContextMenu.Popup className={menu.popup}>
                    <ContextMenu.Item
                      className={menu.item}
                      onClick={() => close([file.path])}
                    >
                      Close
                    </ContextMenu.Item>
                    <ContextMenu.Item
                      className={menu.item}
                      disabled={others.length === 0}
                      onClick={() => close(others)}
                    >
                      Close others
                    </ContextMenu.Item>
                    <ContextMenu.Item
                      className={menu.item}
                      onClick={() => close(files.map((other) => other.path))}
                    >
                      Close all
                    </ContextMenu.Item>
                  </ContextMenu.Popup>
                </ContextMenu.Positioner>
              </ContextMenu.Portal>
            </ContextMenu.Root>
          );
        })}
      </div>
      {files.length > 1 && (
        <Menu.Root>
          <Menu.Trigger
            render={<IconButton label="Switch file" glyph={ChevronDown} />}
          />
          <Menu.Portal>
            <Menu.Positioner align="end" sideOffset={6}>
              <Menu.Popup className={menu.popup}>
                {files.map((file) => (
                  <Menu.Item
                    className={menu.item}
                    key={file.path}
                    onClick={() => open(file.path)}
                  >
                    <FileMark name={nameOf(file.path)} />
                    <span className={styles.path} title={file.path}>
                      {file.path}
                    </span>
                    {file.unsaved && (
                      <span className={styles.changed}>Unsaved</span>
                    )}
                    {at === file.path && <Icon glyph={Check} size={14} />}
                  </Menu.Item>
                ))}
              </Menu.Popup>
            </Menu.Positioner>
          </Menu.Portal>
        </Menu.Root>
      )}
    </>
  );
}
