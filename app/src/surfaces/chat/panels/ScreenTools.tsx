import {
  ArrowDownToLine,
  ChevronDown,
  ChevronUp,
  Search,
  X,
} from "lucide-react";
import {
  type RefObject,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
} from "react";
import { Icon } from "../../../ui/Icon.tsx";
import { IconButton } from "../../../ui/IconButton.tsx";
import type { Screen } from "./screen.ts";
import styles from "./Terminal.module.css";

// Goes to the end of what the screen shows, while that is out of view.
export function Latest({ screen }: { screen: Screen }) {
  const above = useSyncExternalStore(screen.watch, () => screen.aboveBottom);
  return (
    above && (
      <button
        type="button"
        className={styles.latest}
        onClick={() => screen.latest()}
      >
        <Icon glyph={ArrowDownToLine} size={14} />
        Latest output
      </button>
    )
  );
}

// Search only what the screen keeps. Dismissing the bar removes the
// matches and hands the keyboard back.
export function Find({
  label,
  screen,
  input,
  close,
}: {
  label: string;
  screen: Screen;
  input: RefObject<HTMLInputElement | null>;
  close: () => void;
}) {
  const [words, setWords] = useState("");
  const [{ resultCount, resultIndex }, setResults] = useState({
    resultCount: 0,
    resultIndex: -1,
  });
  useLayoutEffect(() => screen.results(setResults), [screen]);
  const move = (back: boolean) => {
    screen.find(words, back ? "previous" : "next");
    input.current?.focus();
  };
  return (
    <div
      className={styles.search}
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.stopPropagation();
          close();
        }
      }}
    >
      <div className={styles.field}>
        <Icon glyph={Search} size={15} />
        <input
          ref={input}
          autoFocus
          aria-label={label}
          placeholder={label}
          autoComplete="off"
          spellCheck={false}
          value={words}
          onChange={(e) => {
            setWords(e.currentTarget.value);
            screen.find(e.currentTarget.value, "first");
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter" && !event.nativeEvent.isComposing) {
              event.preventDefault();
              move(event.shiftKey);
            }
          }}
        />
        {words && (
          <span role="status">
            {resultCount === 0
              ? "No matches"
              : resultCount >= 1000
                ? "1,000+"
                : resultIndex < 0
                  ? resultCount
                  : `${resultIndex + 1} / ${resultCount}`}
          </span>
        )}
      </div>
      <IconButton
        label="Previous match"
        glyph={ChevronUp}
        disabled={!words || !resultCount}
        onClick={() => move(true)}
      />
      <IconButton
        label="Next match"
        glyph={ChevronDown}
        disabled={!words || !resultCount}
        onClick={() => move(false)}
      />
      <IconButton label="Close search" glyph={X} onClick={close} />
    </div>
  );
}
