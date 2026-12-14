import {
  createComponentImplementation,
  type ReactComponentImplementation,
} from "@a2ui/react";
import { spec } from "@a2ui/web_core";
import {
  ActionSchema,
  DynamicNumberSchema,
  DynamicStringSchema,
  DynamicValueSchema,
} from "@a2ui/web_core/v1_0";
import {
  ArrowDown,
  ArrowRight,
  ArrowUp,
  ChevronDown,
  ChevronUp,
  CircleCheck,
  CircleExclamationPoint,
  Clock,
  Hourglass,
  Info,
  type LucideIcon,
  Sheet,
  TriangleExclamationPoint,
} from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { z } from "zod";
import { CopyButton } from "../ui/CopyButton.tsx";
import { Icon } from "../ui/Icon.tsx";
import { IconButton } from "../ui/IconButton.tsx";
import { Prose } from "../ui/Prose.tsx";
import { iconOf } from "./icons.ts";
import {
  DataTable,
  Heatmap,
  Legend,
  type Mark,
  Plot,
  Ranked,
  Segments,
  type Series,
  Spark,
} from "./charts.tsx";
import {
  type How,
  HowSchema,
  numbers,
  show,
  signed,
  texts,
  useWidth,
} from "./numbers.ts";
import { Word } from "./parts.tsx";
import { useStanding } from "./standing.tsx";
import styles from "./surface.module.css";

// The components that show data: figures, charts, tables, notes and the
// like. Their properties are those of the agents' catalog, which the server
// keeps, and which these schemas follow.

// A property of one of A2UI's common types, as the catalog refers to it.
const dynamicString = () =>
  DynamicStringSchema.describe("REF:#/$defs/DynamicString");
const dynamicNumber = () =>
  DynamicNumberSchema.describe("REF:#/$defs/DynamicNumber");
const dynamicValue = () =>
  DynamicValueSchema.describe("REF:#/$defs/DynamicValue");

const ToneSchema = z.enum(["neutral", "info", "good", "warn", "bad", "dusk"]);

// The icon of each tone, which goes with its color: a tone is never told by
// its color alone.
const TONE_ICONS: Record<string, LucideIcon> = {
  info: Info,
  good: CircleCheck,
  warn: TriangleExclamationPoint,
  bad: CircleExclamationPoint,
  dusk: Clock,
  wait: Hourglass,
};

// ---- Badge ---------------------------------------------------------------

const BadgeApi = {
  name: "Badge",
  schema: spec(
    z.object({ text: dynamicString(), tone: dynamicString().optional() }),
    { mixins: [] },
  ),
};

const Badge = createComponentImplementation(BadgeApi, ({ props }) => (
  <Word text={String(props.text ?? "")} tone={props.tone ?? undefined} />
));

// ---- Stat ----------------------------------------------------------------

const StatApi = {
  name: "Stat",
  schema: spec(
    z.object({
      label: dynamicString(),
      value: dynamicValue(),
      ...HowSchema,
      delta: dynamicNumber().optional(),
      deltaFormat: z.enum(["percent", "points", "number"]).optional(),
      against: dynamicString().optional(),
      better: z.enum(["up", "down"]).optional(),
      trend: dynamicValue().optional(),
      caption: dynamicString().optional(),
      weight: z.number().describe("REF:#/$defs/Weight").optional(),
    }),
    { mixins: [] },
  ),
};

const Stat = createComponentImplementation(StatApi, ({ props }) => {
  const raw = props.value;
  const value =
    typeof raw === "number" ? show(raw, props, true) : String(raw ?? "–");
  const delta = props.delta == null ? null : Number(props.delta);
  const good =
    delta != null && delta !== 0 && delta > 0 === (props.better !== "down");
  const shift =
    delta == null
      ? ""
      : props.deltaFormat === "points"
        ? `${(Math.abs(delta) * 100).toFixed(1)} pts`
        : props.deltaFormat === "number"
          ? show(Math.abs(delta), props, true)
          : show(Math.abs(delta), { format: "percent" });
  return (
    <div
      className={styles.stat}
      style={props.weight ? { flexGrow: props.weight } : undefined}
    >
      <span className={styles.statLabel}>{props.label}</span>
      <span className={styles.statValue}>{value}</span>
      {delta != null && (
        <span
          className={styles.delta}
          data-way={delta === 0 ? "flat" : good ? "good" : "bad"}
        >
          <Icon
            glyph={delta === 0 ? ArrowRight : delta > 0 ? ArrowUp : ArrowDown}
            size={12}
          />
          {shift}
          {props.against && <span>{props.against}</span>}
        </span>
      )}
      {props.caption && (
        <span className={styles.statCaption}>{props.caption}</span>
      )}
      <Spark values={numbers(props.trend)} />
    </div>
  );
});

// ---- Chart ---------------------------------------------------------------

const ChartApi = {
  name: "Chart",
  schema: spec(
    z.object({
      kind: z.enum([
        "line",
        "area",
        "bar",
        "hbar",
        "stacked",
        "segments",
        "heatmap",
      ]),
      title: dynamicString().optional(),
      subtitle: dynamicString().optional(),
      labels: dynamicValue().optional(),
      series: dynamicValue().optional(),
      rows: dynamicValue().optional(),
      marks: dynamicValue().optional(),
      ...HowSchema,
      height: z.number().optional(),
      fit: z.boolean().optional(),
    }),
    { mixins: [] },
  ),
};

// seriesOf returns what an agent gave as series, whatever it is.
function seriesOf(value: unknown): Series[] {
  if (!Array.isArray(value)) return [];
  return value.flatMap((each) =>
    each && typeof each === "object"
      ? [
          {
            name: String((each as { name?: unknown }).name ?? ""),
            values: numbers((each as { values?: unknown }).values),
          },
        ]
      : [],
  );
}

const Chart = createComponentImplementation(ChartApi, ({ props }) => {
  const [table, setTable] = useState(false);
  const [ref, width] = useWidth(640);
  const id = useId();
  const labels = texts(props.labels);
  const series = seriesOf(props.series);
  const rows = seriesOf(props.rows);
  const marks = (Array.isArray(props.marks) ? props.marks : []) as Mark[];
  const how: How = props;
  const kind = props.kind;
  let body: ReactNode;
  if (table) {
    body =
      kind === "heatmap" ? (
        <DataTable
          labels={rows.map((row) => row.name)}
          series={labels.map((label, index) => ({
            name: label,
            values: rows.map((row) => row.values[index] ?? NaN),
          }))}
          how={how}
        />
      ) : kind === "segments" || kind === "hbar" ? (
        <DataTable labels={labels} series={series.slice(0, 1)} how={how} />
      ) : (
        <DataTable labels={labels} series={series} how={how} />
      );
  } else if (kind === "hbar") {
    body = <Ranked labels={labels} series={series} how={how} />;
  } else if (kind === "segments") {
    body = (
      <Segments labels={labels} values={series[0]?.values ?? []} how={how} />
    );
  } else if (kind === "heatmap") {
    body = <Heatmap labels={labels} rows={rows} how={how} />;
  } else {
    body = (
      <Plot
        kind={kind}
        labels={labels}
        series={series}
        marks={marks}
        how={how}
        height={props.height ?? 200}
        fit={!!props.fit}
        width={width}
        name={props.title ?? undefined}
      />
    );
  }
  // The legend names the series with their last values: a line, or an
  // area, says where it ends.
  const named =
    !table &&
    (kind === "line" ||
      kind === "area" ||
      kind === "bar" ||
      kind === "stacked") &&
    series.some((each) => each.name);
  return (
    <figure
      className={styles.chart}
      aria-labelledby={props.title ? id : undefined}
    >
      <figcaption className={styles.chartHead}>
        <span>
          {props.title && <b id={id}>{props.title}</b>}
          {props.subtitle && <span>{props.subtitle}</span>}
        </span>
        <IconButton
          label={table ? "Show the chart" : "Show the values as a table"}
          glyph={Sheet}
          pressed={table}
          onClick={() => setTable(!table)}
        />
      </figcaption>
      {named && (
        <Legend
          series={series}
          swatch={kind === "line" ? "line" : "block"}
          how={how}
          last={kind === "line" || kind === "area"}
        />
      )}
      <div ref={ref} className={styles.chartBody}>
        {body}
      </div>
    </figure>
  );
});

// ---- Table ---------------------------------------------------------------

const ColumnSchema = z.object({
  key: z.string(),
  label: z.string(),
  kind: z.enum(["text", "number", "badge", "bar", "delta", "mono"]).optional(),
  tones: z.record(z.string(), ToneSchema).optional(),
  better: z.enum(["up", "down"]).optional(),
  ...HowSchema,
});

type Column = z.infer<typeof ColumnSchema>;

const TableApi = {
  name: "Table",
  schema: spec(
    z.object({
      columns: z.array(ColumnSchema),
      rows: dynamicValue(),
      rowKey: z.string().optional(),
      action: ActionSchema.describe("REF:#/$defs/Action").optional(),
      actionLabel: z.string().optional(),
      shown: z.number().optional(),
    }),
    { mixins: [] },
  ),
};

type Row = Record<string, unknown>;

// A value of a row, as its column says to show it.
function cell(column: Column, value: unknown): ReactNode {
  const kind = column.kind ?? (typeof value === "number" ? "number" : "text");
  if (value == null || value === "") {
    return <span className={styles.none}>–</span>;
  }
  switch (kind) {
    case "number":
      return <>{show(Number(value), column)}</>;
    case "badge":
      return <Word text={String(value)} tone={column.tones?.[String(value)]} />;
    case "bar": {
      const share = Math.max(0, Math.min(1, Number(value)));
      return (
        <span className={styles.cellBar}>
          <b>
            <i style={{ width: `${share * 100}%` }} />
          </b>
          {show(share, { format: "percent", decimals: share < 0.1 ? 1 : 0 })}
        </span>
      );
    }
    case "delta": {
      const number = Number(value);
      const good = number > 0 === (column.better !== "down");
      return (
        <span
          className={styles.delta}
          data-way={number === 0 ? "flat" : good ? "good" : "bad"}
        >
          {signed(
            show(Math.abs(number), {
              ...column,
              format: column.format ?? "percent",
            }),
            number,
          )}
        </span>
      );
    }
    case "mono":
      return <code>{String(value)}</code>;
    default:
      return <>{String(value)}</>;
  }
}

const Table = createComponentImplementation(TableApi, ({ props, context }) => {
  const { locked, busy } = useStanding();
  const [order, setOrder] = useState<[string, 1 | -1] | null>(null);
  const [all, setAll] = useState(false);
  const columns = props.columns ?? [];
  const rows = (Array.isArray(props.rows) ? props.rows : []) as Row[];
  const sorted = order
    ? [...rows].sort((a, b) => {
        const [key, way] = order;
        const left = a[key];
        const right = b[key];
        return (
          (typeof left === "number" && typeof right === "number"
            ? left - right
            : String(left ?? "").localeCompare(String(right ?? ""))) * way
        );
      })
    : rows;
  const limit = props.shown ?? 8;
  const visible = all ? sorted : sorted.slice(0, limit);
  const key = props.rowKey ?? columns[0]?.key;
  const numeric = (column: Column) =>
    ["number", "delta", "bar"].includes(column.kind ?? "") ||
    (!column.kind && typeof rows[0]?.[column.key] === "number");
  const label = props.actionLabel ?? "Open";
  // A row's button sends the row's name with the action's context, and
  // names the row in what the person says. The action is resolved against
  // the data, as A2UI resolves a button's.
  const act = async (name: string) => {
    const { event } = context.componentModel.properties.action as {
      event?: { context?: Record<string, unknown> };
    };
    if (!event) return props.action?.();
    const resolved = await context.dataContext.resolveAction(
      {
        event: {
          ...event,
          context: { row: name, ...event.context },
          userMessage: `${label} ${name}`,
        },
      },
      { userActivation: true },
    );
    if (resolved) {
      await context.dispatchAction(resolved as Record<string, unknown>);
    }
  };
  return (
    <div className={styles.tableBox}>
      <table className={styles.table}>
        <thead>
          <tr>
            {columns.map((column) => {
              const by = order?.[0] === column.key ? order[1] : 0;
              return (
                <th
                  key={column.key}
                  data-number={numeric(column) || undefined}
                  aria-sort={
                    by === 1
                      ? "ascending"
                      : by === -1
                        ? "descending"
                        : undefined
                  }
                >
                  <button
                    type="button"
                    onClick={() =>
                      setOrder(
                        by === -1 ? null : [column.key, by === 1 ? -1 : 1],
                      )
                    }
                  >
                    {column.label}
                    {by !== 0 && (
                      <Icon glyph={by === 1 ? ArrowUp : ArrowDown} size={12} />
                    )}
                  </button>
                </th>
              );
            })}
            {props.action && <th aria-label={label} />}
          </tr>
        </thead>
        <tbody>
          {visible.map((row, index) => {
            const name = String((key && row[key]) ?? index + 1);
            return (
              <tr key={name + index}>
                {columns.map((column) => (
                  <td
                    key={column.key}
                    data-number={numeric(column) || undefined}
                  >
                    {cell(column, row[column.key])}
                  </td>
                ))}
                {props.action && (
                  <td className={styles.rowAction}>
                    <button
                      type="button"
                      aria-label={`${label} ${name}`}
                      disabled={locked || !!busy}
                      onClick={() => void act(name)}
                    >
                      {label}
                    </button>
                  </td>
                )}
              </tr>
            );
          })}
        </tbody>
      </table>
      {sorted.length > limit && (
        <button
          type="button"
          className={styles.more}
          onClick={() => setAll(!all)}
        >
          <Icon glyph={all ? ChevronUp : ChevronDown} size={14} />
          {all ? "Show fewer" : `Show all ${sorted.length}`}
        </button>
      )}
    </div>
  );
});

// ---- Progress ------------------------------------------------------------

const ProgressApi = {
  name: "Progress",
  schema: spec(
    z.object({
      value: dynamicNumber(),
      label: dynamicString().optional(),
      caption: dynamicString().optional(),
      tone: dynamicString().optional(),
    }),
    { mixins: [] },
  ),
};

const Progress = createComponentImplementation(ProgressApi, ({ props }) => {
  const value = Math.max(0, Math.min(1, Number(props.value ?? 0)));
  const tone = props.tone || (value >= 1 ? "good" : "info");
  return (
    <div className={styles.progress} data-tone={tone}>
      <span className={styles.progressHead}>
        <span>{props.label}</span>
        <b>{show(value, { format: "percent", decimals: 0 })}</b>
      </span>
      <span
        className={styles.meter}
        role="progressbar"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(value * 100)}
        aria-label={props.label ?? undefined}
      >
        <i style={{ width: `${value * 100}%` }} />
      </span>
      {props.caption && <small>{props.caption}</small>}
    </div>
  );
});

// ---- Timeline ------------------------------------------------------------

const TimelineApi = {
  name: "Timeline",
  schema: spec(z.object({ items: dynamicValue() }), { mixins: [] }),
};

interface Moment {
  time?: string;
  title: string;
  text?: string;
  tone?: string;
}

const Timeline = createComponentImplementation(TimelineApi, ({ props }) => {
  const items = (Array.isArray(props.items) ? props.items : []) as Moment[];
  return (
    <ol className={styles.timeline}>
      {items.map((item, index) => {
        const glyph = item.tone ? TONE_ICONS[item.tone] : undefined;
        return (
          <li key={index} data-tone={item.tone || "neutral"}>
            <span className={styles.moment}>
              {glyph ? <Icon glyph={glyph} size={14} /> : <i />}
            </span>
            <span className={styles.momentBody}>
              <span className={styles.momentHead}>
                <b>{String(item.title ?? "")}</b>
                {item.time && <time>{String(item.time)}</time>}
              </span>
              {item.text && <span>{String(item.text)}</span>}
            </span>
          </li>
        );
      })}
    </ol>
  );
});

// ---- KeyValue ------------------------------------------------------------

const KeyValueApi = {
  name: "KeyValue",
  schema: spec(
    z.object({ items: dynamicValue(), columns: z.number().optional() }),
    { mixins: [] },
  ),
};

const KeyValue = createComponentImplementation(KeyValueApi, ({ props }) => {
  const items = (Array.isArray(props.items) ? props.items : []) as {
    label: string;
    value: string | number;
    mono?: boolean;
  }[];
  return (
    <dl
      className={styles.pairs}
      style={{
        gridTemplateColumns: `repeat(${Math.max(1, Math.min(4, props.columns ?? 2))}, minmax(0, 1fr))`,
      }}
    >
      {items.map((item, index) => (
        <div key={`${item.label}${index}`}>
          <dt>{String(item.label ?? "")}</dt>
          <dd data-mono={item.mono || undefined}>
            {typeof item.value === "number"
              ? show(item.value)
              : String(item.value ?? "–")}
          </dd>
        </div>
      ))}
    </dl>
  );
});

// ---- Code ----------------------------------------------------------------

const CodeApi = {
  name: "Code",
  schema: spec(
    z.object({
      code: dynamicString(),
      language: z.string().optional(),
      title: dynamicString().optional(),
    }),
    { mixins: [] },
  ),
};

const Code = createComponentImplementation(CodeApi, ({ props }) => {
  const code = String(props.code ?? "");
  return (
    <div className={styles.code}>
      <span className={styles.codeHead}>
        <span>{props.title || props.language || "Code"}</span>
        {props.title && props.language && <small>{props.language}</small>}
        <CopyButton text={code} what="code" />
      </span>
      <pre>
        <code>{code}</code>
      </pre>
    </div>
  );
});

// ---- Notice --------------------------------------------------------------

const NoticeApi = {
  name: "Notice",
  schema: spec(
    z.object({
      text: dynamicString(),
      title: dynamicString().optional(),
      tone: z.enum(["info", "good", "warn", "bad", "wait"]).optional(),
      icon: z.string().optional(),
    }),
    { mixins: [] },
  ),
};

const Notice = createComponentImplementation(NoticeApi, ({ props }) => {
  const tone = props.tone ?? "info";
  return (
    <div className={styles.notice} data-tone={tone}>
      <Icon glyph={iconOf(props.icon ?? "") ?? TONE_ICONS[tone] ?? Info} />
      <div>
        {props.title && <b>{props.title}</b>}
        <Prose text={String(props.text ?? "")} />
      </div>
    </div>
  );
});

export const DATA: ReactComponentImplementation[] = [
  Badge,
  Stat,
  Chart,
  Table,
  Progress,
  Timeline,
  KeyValue,
  Code,
  Notice,
];
