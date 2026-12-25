import { Popover } from "@base-ui/react/popover";
import { Check, ChevronDown } from "lucide-react";
import { useState } from "react";
import { Calendar } from "../../ui/Calendar.tsx";
import { Icon } from "../../ui/Icon.tsx";
import menu from "../../ui/menu.module.css";
import select from "../../ui/Select.module.css";
import { daysOf, periodName, presets } from "./period.ts";
import styles from "./PeriodPicker.module.css";
import { useMinute, usePeriod } from "./useUsage.ts";

// The period that usage is shown of, behind its name: one until now, or days
// of the calendar. A day shows at once, and the calendar stays for another,
// with which it is all the days between the two.
export function PeriodPicker({ quiet = false }: { quiet?: boolean }) {
  const [period, choose] = usePeriod();
  const [open, setOpen] = useState(false);
  const now = useMinute();
  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Trigger
        className={quiet ? select.quiet : styles.field}
        aria-label={`Period: ${periodName(period)}`}
      >
        <span>{periodName(period)}</span>
        <span className={select.caret}>
          <Icon glyph={ChevronDown} size={14} bold />
        </span>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Positioner align="end" sideOffset={6} collisionPadding={12}>
          <Popover.Popup
            className={`${menu.popup} ${styles.popup}`}
            aria-label="Period"
          >
            <div className={styles.presets}>
              {presets.map(({ value, name }) => (
                <button
                  type="button"
                  key={value}
                  aria-pressed={value === period}
                  onClick={() => {
                    choose(value);
                    setOpen(false);
                  }}
                >
                  <span className={menu.check}>
                    {value === period && <Icon glyph={Check} />}
                  </span>
                  {name}
                </button>
              ))}
            </div>
            <Calendar
              days={daysOf(period, now)}
              onPick={(days, all) => {
                choose(days);
                if (all) setOpen(false);
              }}
            />
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}
