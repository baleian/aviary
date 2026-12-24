import { ArrowDown, ArrowUp } from "lucide-react";
import type { ReactNode } from "react";
import { Icon } from "./Icon.tsx";
import styles from "./Table.module.css";

// A column: its name, whether it has numbers, and the order that its name
// puts the rows in when it is pressed.
export interface Column<Order extends string> {
  name: string;
  note?: string;
  number?: boolean;
  order?: Order;
}

// A table of many, each in a row under the names of the columns. The rows
// are children, and className has the widths of the columns, --columns.
// Pressing the name of a column that has an order puts the rows in it, the
// largest first or else by name, and pressing it again takes that back.
export function Table<Order extends string>({
  label,
  columns,
  order,
  onOrder,
  className = "",
  children,
}: {
  label: string;
  columns: readonly Column<Order>[];
  order?: Order;
  onOrder?: (order: Order | undefined) => void;
  className?: string;
  children: ReactNode;
}) {
  return (
    <div
      role="table"
      aria-label={label}
      className={`${styles.table} ${className}`}
    >
      <div role="row" className={styles.names}>
        {columns.map((column) => {
          const on = !!column.order && column.order === order;
          return (
            <span
              key={column.name}
              role="columnheader"
              title={column.note}
              data-number={column.number || undefined}
              aria-sort={
                on ? (column.number ? "descending" : "ascending") : undefined
              }
            >
              {column.order ? (
                <button
                  type="button"
                  onClick={() => onOrder?.(on ? undefined : column.order)}
                >
                  {column.name}
                  <Icon glyph={column.number ? ArrowDown : ArrowUp} size={12} />
                </button>
              ) : (
                column.name
              )}
            </span>
          );
        })}
      </div>
      {children}
    </div>
  );
}
