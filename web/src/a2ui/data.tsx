import {
  createComponentImplementation,
  type ReactComponentImplementation,
} from "@a2ui/react";
import { CommonSchemas } from "@a2ui/web_core/v1_0";
import { type ReactNode, useId, useState } from "react";
import { z } from "zod";
import { cls } from "../lib/cls.ts";
import { CodeBlock, Markdown } from "../screens/workspace/Markdown.tsx";
import { CopyButton } from "../ui/CopyButton.tsx";
import { Icon } from "../ui/Icon.tsx";
import { ICONS, type IconName } from "../ui/icons.ts";
import {
  Cell,
  type Column,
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
  texts,
  useWidth,
} from "./numbers.ts";
import { useStanding } from "./standing.ts";

// Components that show data: figures, charts, tables, notices and the like.
// Their colours follow the categorical palette of the console in a fixed
// order, and every chart can be read as a table too.

// ---- Badge -----------------------------------------------------------------

const ToneSchema = z.enum(["neutral", "info", "good", "warn", "bad", "dusk"]);

const BadgeApi = {
  name: "Badge",
  schema: z.object({
    text: CommonSchemas.DynamicString,
    tone: CommonSchemas.DynamicString.optional(),
  }),
};

const Badge = createComponentImplementation(BadgeApi, ({ props }) => (
  <span className={cls("a2-badge", `t-${props.tone || "neutral"}`)}>
    {props.text}
  </span>
));

// ---- Stat --------------------------------------------------------------------

const StatApi = {
  name: "Stat",
  schema: z.object({
    label: CommonSchemas.DynamicString,
    value: CommonSchemas.DynamicValue,
    ...HowSchema,
    // The change against an earlier period, as a share of it, and the name
    // of that period.
    delta: CommonSchemas.DynamicNumber.optional(),
    deltaFormat: z.enum(["percent", "points", "number"]).optional(),
    against: CommonSchemas.DynamicString.optional(),
    // Which way is better.
    better: z.enum(["up", "down"]).optional(),
    trend: CommonSchemas.DynamicValue.optional(),
    caption: CommonSchemas.DynamicString.optional(),
    weight: z.number().optional(),
  }),
};

const Stat = createComponentImplementation(StatApi, ({ props }) => {
  const raw = props.value;
  const value =
    typeof raw === "number" ? show(raw, props, true) : String(raw ?? "–");
  const delta = props.delta == null ? null : Number(props.delta);
  const better = props.better ?? "up";
  const good = delta != null && delta !== 0 && delta > 0 === (better === "up");
  const shift =
    delta == null
      ? ""
      : props.deltaFormat === "points"
        ? `${Math.abs(delta).toFixed(1)} pts`
        : props.deltaFormat === "number"
          ? show(Math.abs(delta), props, true)
          : show(Math.abs(delta), { format: "percent" });
  return (
    <div
      className="a2-stat"
      style={props.weight ? { flex: props.weight } : undefined}
    >
      <span className="a2-stat-l">{props.label}</span>
      <b className="a2-stat-v">{value}</b>
      {delta != null && (
        <span
          className={cls(
            "a2-delta",
            delta === 0 ? "flat" : good ? "good" : "bad",
          )}
        >
          <Icon name={delta === 0 ? "arrow" : delta > 0 ? "up" : "dn"} />
          {shift}
          {props.against && <small> {props.against}</small>}
        </span>
      )}
      {props.caption && <span className="a2-stat-c">{props.caption}</span>}
      <Spark values={numbers(props.trend)} />
    </div>
  );
});

// ---- Chart -------------------------------------------------------------------

const ChartApi = {
  name: "Chart",
  schema: z.object({
    kind: z.enum([
      "line",
      "area",
      "bar",
      "hbar",
      "stacked",
      "segments",
      "heatmap",
    ]),
    title: CommonSchemas.DynamicString.optional(),
    subtitle: CommonSchemas.DynamicString.optional(),
    // The categories along the chart, and the series of values at each.
    labels: CommonSchemas.DynamicValue.optional(),
    series: CommonSchemas.DynamicValue.optional(),
    // The rows of a heatmap, each of which is a series.
    rows: CommonSchemas.DynamicValue.optional(),
    // Moments to mark along a line or an area: the index of the category
    // and what happened.
    marks: CommonSchemas.DynamicValue.optional(),
    ...HowSchema,
    height: z.number().optional(),
    // Whether the scale starts at the lowest value rather than at zero.
    fit: z.boolean().optional(),
  }),
};

const Chart = createComponentImplementation(ChartApi, ({ props }) => {
  const [table, setTable] = useState(false);
  const [ref, width] = useWidth(640);
  const labels = texts(props.labels);
  const series = (Array.isArray(props.series) ? props.series : []) as Series[];
  const rows = (Array.isArray(props.rows) ? props.rows : []) as Series[];
  const marks = (Array.isArray(props.marks) ? props.marks : []) as Mark[];
  const how: How = props;
  const kind = props.kind;
  const id = useId();
  const swatches = kind === "line" ? "line" : "box";
  let body: ReactNode;
  if (table) {
    body =
      kind === "heatmap" ? (
        <DataTable
          labels={rows.map((row) => row.name)}
          series={labels.map((label, index) => ({
            name: label,
            values: rows.map((row) => row.values[index]),
          }))}
          how={how}
        />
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
      <>
        <Plot
          kind={kind}
          labels={labels}
          series={series}
          marks={marks}
          how={how}
          height={props.height ?? 220}
          fit={!!props.fit}
          width={width}
        />
        <Legend series={series} swatch={swatches} />
      </>
    );
  }
  return (
    <figure className="a2-chart" aria-labelledby={props.title ? id : undefined}>
      <figcaption className="a2-chart-h">
        <span>
          {props.title && <b id={id}>{props.title}</b>}
          {props.subtitle && <small>{props.subtitle}</small>}
        </span>
        <button
          type="button"
          className={cls("ib sm", table && "on")}
          title={table ? "Show the chart" : "Show the data as a table"}
          aria-pressed={table}
          onClick={() => setTable(!table)}
        >
          <Icon name={table ? "spark" : "list"} />
        </button>
      </figcaption>
      <div ref={ref} className="a2-chart-b">
        {body}
      </div>
    </figure>
  );
});

// ---- Table -------------------------------------------------------------------

const ColumnSchema = z.object({
  key: z.string(),
  label: z.string(),
  // How the cells show: as text, a number, a badge whose tone the value
  // names in tones, a bar of a share from 0 to 1, a change, or code.
  kind: z.enum(["text", "number", "badge", "bar", "delta", "mono"]).optional(),
  tones: z.record(z.string(), ToneSchema).optional(),
  ...HowSchema,
});

const TableApi = {
  name: "Table",
  schema: z.object({
    columns: z.array(ColumnSchema),
    rows: CommonSchemas.DynamicValue,
    // The column whose value names a row, the value of the row that was
    // chosen last, and what choosing a row does.
    rowKey: z.string().optional(),
    selected: CommonSchemas.DynamicString.optional(),
    action: CommonSchemas.Action.optional(),
    actionLabel: z.string().optional(),
    // How many rows show before the rest are asked for.
    shown: z.number().optional(),
  }),
};

type Row = Record<string, unknown>;

const Table = createComponentImplementation(TableApi, ({ props }) => {
  const { locked } = useStanding();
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
  return (
    <div className="a2-table-w">
      <table className="a2-table">
        <thead>
          <tr>
            {columns.map((column) => {
              const by = order?.[0] === column.key ? order[1] : 0;
              return (
                <th
                  key={column.key}
                  className={cls(numeric(column) && "num")}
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
                    {by !== 0 && <Icon name={by === 1 ? "up" : "dn"} />}
                  </button>
                </th>
              );
            })}
            {props.action && <th />}
          </tr>
        </thead>
        <tbody>
          {visible.map((row, index) => {
            const name = String(row[key] ?? index);
            return (
              <tr
                key={name + index}
                className={cls(props.selected === name && "on")}
              >
                {columns.map((column) => (
                  <td
                    key={column.key}
                    className={cls(numeric(column) && "num")}
                  >
                    <Cell column={column} value={row[column.key]} />
                  </td>
                ))}
                {props.action && (
                  <td className="a2-act">
                    <button
                      type="button"
                      className="btn sec sm"
                      disabled={locked}
                      onClick={() => {
                        props.setSelected?.(name);
                        void props.action?.();
                      }}
                    >
                      {props.actionLabel ?? "Open"}
                    </button>
                  </td>
                )}
              </tr>
            );
          })}
        </tbody>
      </table>
      {sorted.length > limit && (
        <button type="button" className="a2-more" onClick={() => setAll(!all)}>
          <Icon name={all ? "up" : "dn"} />
          {all ? "Show fewer" : `Show all ${sorted.length}`}
        </button>
      )}
    </div>
  );
});

// ---- Progress ----------------------------------------------------------------

const ProgressApi = {
  name: "Progress",
  schema: z.object({
    // How far, from 0 to 1.
    value: CommonSchemas.DynamicNumber,
    label: CommonSchemas.DynamicString.optional(),
    caption: CommonSchemas.DynamicString.optional(),
    tone: CommonSchemas.DynamicString.optional(),
  }),
};

const Progress = createComponentImplementation(ProgressApi, ({ props }) => {
  const value = Math.max(0, Math.min(1, Number(props.value ?? 0)));
  const tone = props.tone || (value >= 1 ? "good" : "info");
  return (
    <div className={cls("a2-progress", `t-${tone}`, value < 1 && "moving")}>
      <span className="a2-progress-h">
        <span>{props.label}</span>
        <b>{show(value, { format: "percent", decimals: 0 })}</b>
      </span>
      <span
        className="a2-meter"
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

// ---- Timeline ----------------------------------------------------------------

const TimelineApi = {
  name: "Timeline",
  schema: z.object({
    items: CommonSchemas.DynamicValue,
  }),
};

interface Moment {
  time?: string;
  title: string;
  text?: string;
  tone?: string;
}

const MOMENT_ICONS: Record<string, IconName> = {
  good: "ok",
  bad: "fail",
  warn: "warn",
  info: "info",
  dusk: "clock",
};

const Timeline = createComponentImplementation(TimelineApi, ({ props }) => {
  const items = (Array.isArray(props.items) ? props.items : []) as Moment[];
  return (
    <ol className="a2-timeline">
      {items.map((item, index) => (
        <li key={index} className={`t-${item.tone || "neutral"}`}>
          <span className="a2-tl-dot">
            {item.tone && MOMENT_ICONS[item.tone] && (
              <Icon name={MOMENT_ICONS[item.tone]} />
            )}
          </span>
          <span className="a2-tl-b">
            <span className="a2-tl-h">
              <b>{item.title}</b>
              {item.time && <time>{item.time}</time>}
            </span>
            {item.text && <span className="a2-tl-t">{item.text}</span>}
          </span>
        </li>
      ))}
    </ol>
  );
});

// ---- KeyValue ----------------------------------------------------------------

const KeyValueApi = {
  name: "KeyValue",
  schema: z.object({
    items: CommonSchemas.DynamicValue,
    columns: z.number().optional(),
  }),
};

const KeyValue = createComponentImplementation(KeyValueApi, ({ props }) => {
  const items = (Array.isArray(props.items) ? props.items : []) as {
    label: string;
    value: string;
    mono?: boolean;
  }[];
  return (
    <dl
      className="a2-kv"
      style={{
        gridTemplateColumns: `repeat(${props.columns ?? 2}, minmax(0, 1fr))`,
      }}
    >
      {items.map((item) => (
        <div key={item.label}>
          <dt>{item.label}</dt>
          <dd className={cls(item.mono && "mono")}>{String(item.value)}</dd>
        </div>
      ))}
    </dl>
  );
});

// ---- Code --------------------------------------------------------------------

const CodeApi = {
  name: "Code",
  schema: z.object({
    code: CommonSchemas.DynamicString,
    language: z.string().optional(),
    title: CommonSchemas.DynamicString.optional(),
  }),
};

const Code = createComponentImplementation(CodeApi, ({ props }) => {
  const code = String(props.code ?? "");
  return (
    <div className="a2-code">
      <span className="a2-code-h">
        <Icon name="code" />
        <b>{props.title || props.language || "Code"}</b>
        {props.title && props.language && (
          <span className="tag">{props.language}</span>
        )}
        <CopyButton text={code} what="code" />
      </span>
      <CodeBlock text={code} language={props.language} />
    </div>
  );
});

// ---- Notice ------------------------------------------------------------------

const NoticeApi = {
  name: "Notice",
  schema: z.object({
    text: CommonSchemas.DynamicString,
    title: CommonSchemas.DynamicString.optional(),
    tone: z.enum(["info", "good", "warn", "bad", "wait"]).optional(),
    icon: z.string().optional(),
  }),
};

const NOTICE_ICONS: Record<string, IconName> = {
  info: "info",
  good: "ok",
  warn: "warn",
  bad: "fail",
  wait: "plug",
};

const Notice = createComponentImplementation(NoticeApi, ({ props }) => {
  const tone = props.tone ?? "info";
  return (
    <div className={cls("a2-notice", tone)}>
      <span className="a2-notice-i">
        <Icon
          name={
            ICONS.includes(props.icon as IconName)
              ? (props.icon as IconName)
              : NOTICE_ICONS[tone]
          }
          className="lg"
        />
      </span>
      <div>
        {props.title && <b>{props.title}</b>}
        <Markdown text={String(props.text ?? "")} />
      </div>
    </div>
  );
});

export const DATA_PARTS: ReactComponentImplementation[] = [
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
