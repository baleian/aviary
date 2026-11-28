import { type ReactNode, useSyncExternalStore } from "react";
import { Group, Panel, Separator } from "react-resizable-panels";
import { cls } from "../../lib/cls.ts";
import { prefs } from "../../lib/prefs.ts";
import { Icon } from "../../ui/Icon.tsx";

// What the pane beside a conversation shows: the session's details, its file
// tree, or the tree with open files.
export type Beside = "details" | "tree" | "files";

// The pane the caller has open beside conversations, if any.
export type Pane = "files" | "details" | null;

// Each pane's default, minimum and maximum width: in pixels, or as a
// percentage of the conversation and the pane together.
const WIDTHS: Record<
  Beside,
  { first: number | string; least: number; most: number | string }
> = {
  details: { first: 316, least: 264, most: 460 },
  tree: { first: 316, least: 240, most: 560 },
  files: { first: "62%", least: 440, most: "82%" },
};

// A conversation's minimum width, in pixels.
const LEAST = 340;

// A window this narrow has no room for a pane beside the conversation.
const NARROW = "(max-width: 1240px)";

function useNarrow(): boolean {
  return useSyncExternalStore(
    (listener) => {
      const media = window.matchMedia?.(NARROW);
      media?.addEventListener("change", listener);
      return () => media?.removeEventListener("change", listener);
    },
    () => window.matchMedia?.(NARROW).matches ?? false,
  );
}

// widthOf returns the width the caller last gave a pane, or its default.
const widthOf = (beside: Beside) =>
  prefs.get("pane." + beside) ?? WIDTHS[beside].first;

// Split is a conversation with a pane beside it, if one shows. Dragging the
// divider, or moving it with the arrow keys, resizes them, and each kind of
// pane keeps its own width. In a narrow window the files cover the
// conversation and the details do not show.
export function Split({
  beside,
  side,
  children,
}: {
  beside?: Beside;
  side?: ReactNode;
  children: ReactNode;
}) {
  const narrow = useNarrow();
  const shown = !!side && !!beside && !narrow;
  return (
    <div className="work">
      <Group
        onLayoutChanged={(layout, how) => {
          if (how.isUserInteraction && beside && layout[beside] !== undefined) {
            prefs.set("pane." + beside, layout[beside] + "%");
          }
        }}
      >
        <Panel id="main" minSize={LEAST}>
          {children}
        </Panel>
        {shown && (
          <Separator className="grip">
            <i />
          </Separator>
        )}
        {shown && (
          // The panel's id is the kind of pane, so that each kind keeps its
          // own width; its content stays mounted as the kind changes.
          <Panel
            id={beside}
            defaultSize={widthOf(beside)}
            minSize={WIDTHS[beside].least}
            maxSize={WIDTHS[beside].most}
          >
            {side}
          </Panel>
        )}
      </Group>
      {narrow && side && beside !== "details" && (
        <div className="over-pane">{side}</div>
      )}
    </div>
  );
}

// PaneButtons show and hide the panes beside a conversation: the session's
// files, if it has any to show, and its details.
export function PaneButtons({
  pane,
  files,
  onPane,
}: {
  pane: Pane;
  // Whether there is a session with files to show.
  files: boolean;
  onPane: (pane: Pane) => void;
}) {
  return (
    <>
      {files && (
        <button
          className={cls("btn sec sm", pane === "files" && "tog")}
          type="button"
          aria-pressed={pane === "files"}
          onClick={() => onPane(pane === "files" ? null : "files")}
        >
          <Icon name="folder" />
          <span>Files</span>
        </button>
      )}
      <button
        className={cls("btn sec sm dtl", pane === "details" && "tog")}
        type="button"
        aria-pressed={pane === "details"}
        onClick={() => onPane(pane === "details" ? null : "details")}
      >
        <Icon name="panel" />
        <span>Details</span>
      </button>
    </>
  );
}
