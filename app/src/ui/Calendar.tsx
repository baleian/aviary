import { ChevronLeft, ChevronRight } from "lucide-react";
import { type KeyboardEvent, useRef, useState } from "react";
import { flushSync } from "react-dom";
import styles from "./Calendar.module.css";
import { IconButton } from "./IconButton.tsx";
import { dayOf, midnight } from "./when.ts";

const month = new Intl.DateTimeFormat("en-US", {
  month: "long",
  year: "numeric",
});
const whole = new Intl.DateTimeFormat("en-US", { dateStyle: "full" });
const weekdays = [
  "Monday",
  "Tuesday",
  "Wednesday",
  "Thursday",
  "Friday",
  "Saturday",
  "Sunday",
];

// Days of the calendar, as 2026-12-01: the first and the last.
export interface Days {
  from: string;
  to: string;
}
const between = (one: string, other: string): Days =>
  one < other ? { from: one, to: other } : { from: other, to: one };

// The day that is so many days after another, or months.
function daysOn(day: string, by: number) {
  const at = midnight(day);
  return dayOf(new Date(at.getFullYear(), at.getMonth(), at.getDate() + by));
}
function monthsOn(day: string, by: number) {
  const at = midnight(day);
  const last = new Date(at.getFullYear(), at.getMonth() + by + 1, 0);
  last.setDate(Math.min(at.getDate(), last.getDate()));
  return dayOf(last);
}
// 0 for a Monday.
const weekdayOf = (day: string) => (midnight(day).getDay() + 6) % 7;

// Where the arrows and the other keys lead from a day.
const keys: Record<string, (day: string) => string> = {
  ArrowLeft: (day) => daysOn(day, -1),
  ArrowRight: (day) => daysOn(day, 1),
  ArrowUp: (day) => daysOn(day, -7),
  ArrowDown: (day) => daysOn(day, 7),
  Home: (day) => daysOn(day, -weekdayOf(day)),
  End: (day) => daysOn(day, 6 - weekdayOf(day)),
  PageUp: (day) => monthsOn(day, -1),
  PageDown: (day) => monthsOn(day, 1),
};

// The days of a month up to today. A person picks one, and then another for
// all that are between the two: onPick has either, and whether that is all.
export function Calendar({
  days,
  onPick,
}: {
  days?: Days;
  onPick: (days: Days, all: boolean) => void;
}) {
  const [today] = useState(() => dayOf(new Date()));
  // Where the keyboard is, in the month that shows.
  const [at, setAt] = useState(days && days.to < today ? days.to : today);
  const [first, setFirst] = useState<string>();
  const [over, setOver] = useState<string>();
  const grid = useRef<HTMLDivElement>(null);
  const start = daysOn(at, 1 - midnight(at).getDate());
  const count = midnight(daysOn(monthsOn(start, 1), -1)).getDate();
  const cells = [
    ...Array.from({ length: weekdayOf(start) }, () => undefined),
    ...Array.from({ length: count }, (_, index) => daysOn(start, index)),
  ];
  const weeks = Array.from({ length: Math.ceil(cells.length / 7) }, (_, week) =>
    cells.slice(week * 7, week * 7 + 7),
  );
  const shown = first ? between(first, over ?? first) : days;
  const go = (day: string) => setAt(day > today ? today : day);
  const pick = (day: string) => {
    setAt(day);
    setOver(undefined);
    setFirst(first ? undefined : day);
    onPick(between(first ?? day, day), !!first);
  };
  const key = (event: KeyboardEvent) => {
    const lead = keys[event.key];
    if (!lead || event.altKey || event.ctrlKey || event.metaKey) return;
    event.preventDefault();
    flushSync(() => go(lead(at)));
    grid.current!.querySelector<HTMLElement>("[tabindex='0']")!.focus();
  };
  const name = month.format(midnight(at));
  return (
    <div className={styles.calendar}>
      <header>
        <b aria-live="polite">{name}</b>
        <IconButton
          label="Month before"
          glyph={ChevronLeft}
          onClick={() => go(monthsOn(at, -1))}
        />
        <IconButton
          label="Month after"
          glyph={ChevronRight}
          disabled={today.startsWith(at.slice(0, 7))}
          onClick={() => go(monthsOn(at, 1))}
        />
      </header>
      <div role="grid" aria-label={name} ref={grid} onKeyDown={key}>
        <div role="row">
          {weekdays.map((day) => (
            <span role="columnheader" aria-label={day} key={day}>
              {day.slice(0, 2)}
            </span>
          ))}
        </div>
        {weeks.map((week, index) => (
          <div role="row" key={index}>
            {week.map((day, index) =>
              day === undefined ? (
                <span role="gridcell" key={index} />
              ) : (
                <span
                  role="gridcell"
                  key={index}
                  aria-selected={
                    !!shown && shown.from <= day && day <= shown.to
                  }
                  data-from={day === shown?.from || undefined}
                  data-to={day === shown?.to || undefined}
                >
                  <button
                    type="button"
                    tabIndex={day === at ? 0 : -1}
                    disabled={day > today}
                    aria-label={whole.format(midnight(day))}
                    aria-current={day === today ? "date" : undefined}
                    onClick={() => pick(day)}
                    onPointerEnter={() => setOver(day)}
                    onFocus={() => setOver(day)}
                  >
                    {midnight(day).getDate()}
                  </button>
                </span>
              ),
            )}
          </div>
        ))}
      </div>
    </div>
  );
}
