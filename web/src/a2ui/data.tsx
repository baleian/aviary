import {
  createComponentImplementation,
  type ReactComponentImplementation,
} from "@a2ui/react";
import { spec } from "@a2ui/web_core";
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
// Their colors follow the web UI's categorical palette in a fixed order, and
// every chart can also be read as a table.

// ---- Badge -----------------------------------------------------------------

const ToneSchema = z.enum(["neutral", "info", "good", "warn", "bad", "dusk"]);

// The catalog tells agents about these components through their schema
// descriptions. Properties of A2UI's common types are described the way the
// basic catalog describes them, so that the binder still resolves them, and
// spec describes each component the same way.
const dynamicString = (description: string) =>
  CommonSchemas.DynamicString.describe(
    `REF:#/$defs/DynamicString|${description}`,
  );
const dynamicNumber = (description: string) =>
  CommonSchemas.DynamicNumber.describe(
    `REF:#/$defs/DynamicNumber|${description}`,
  );
const dynamicValue = (description: string) =>
  CommonSchemas.DynamicValue.describe(
    `REF:#/$defs/DynamicValue|${description}`,
  );

const WEIGHT = z
  .number()
  .describe(
    "The relative weight of this component within a Row or Column, as the CSS flex-grow property.",
  )
  .optional();

const BadgeApi = {
  name: "Badge",
  schema: spec(
    z
      .object({
        text: dynamicString("The label."),
        tone: dynamicString(
          "The color of the label: neutral, info, good, warn, bad or dusk.",
        ).optional(),
      })
      .describe("A short label in a colored pill, such as a status."),
    { mixins: [] },
  ),
};

const Badge = createComponentImplementation(BadgeApi, ({ props }) => (
  <span className={cls("a2-badge", `t-${props.tone || "neutral"}`)}>
    {props.text}
  </span>
));

// ---- Stat --------------------------------------------------------------------

const StatApi = {
  name: "Stat",
  schema: spec(
    z
      .object({
        label: dynamicString("What the figure is."),
        value: dynamicValue(
          "The figure: a number, written as format says, or a text.",
        ),
        ...HowSchema,
        delta: dynamicNumber(
          "The change against an earlier period, as deltaFormat says. Defaults to a share of the figure, 0.12 for 12%.",
        ).optional(),
        deltaFormat: z
          .enum(["percent", "points", "number"])
          .describe(
            "How delta is given and written: percent, a share of the figure, 0.12 for 12%; points, the change of a percent figure in its units, 0.003 for 0.3 pts; or number, the change in the units and format of the figure.",
          )
          .optional(),
        against: dynamicString(
          'The earlier period of delta, such as "vs last week".',
        ).optional(),
        better: z
          .enum(["up", "down"])
          .describe("Which way of delta is good. Defaults to up.")
          .optional(),
        trend: dynamicValue(
          "Recent values, oldest first, drawn as a small line: [numbers].",
        ).optional(),
        caption: dynamicString("A note under the figure.").optional(),
        weight: WEIGHT,
      })
      .describe(
        "A figure with its label and how it changed, such as a headline number of a dashboard.",
      ),
    { mixins: [] },
  ),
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
        ? `${(Math.abs(delta) * 100).toFixed(1)} pts`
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
  schema: spec(
    z
      .object({
        kind: z
          .enum([
            "line",
            "area",
            "bar",
            "hbar",
            "stacked",
            "segments",
            "heatmap",
          ])
          .describe(
            "line, area or bar for series along the labels, stacked for bars of the series one on another, hbar for bars of the first series ranked, segments for the parts of a whole in the first series, and heatmap for rows of values across the labels.",
          ),
        title: dynamicString("The title of the chart.").optional(),
        subtitle: dynamicString("A line under the title.").optional(),
        labels: dynamicValue(
          "The categories along the chart, such as days or months: [texts].",
        ).optional(),
        series: dynamicValue(
          'The series of values: [{"name": text, "values": [a number for each label]}].',
        ).optional(),
        rows: dynamicValue(
          'The rows of a heatmap, in place of series: [{"name": text, "values": [a number for each label]}].',
        ).optional(),
        marks: dynamicValue(
          'Moments to mark along a line or an area: [{"at": the index of a label, "label": text}].',
        ).optional(),
        ...HowSchema,
        height: z
          .number()
          .describe("The height of the plot in pixels. Defaults to 220.")
          .optional(),
        fit: z
          .boolean()
          .describe(
            "Whether the scale starts at the lowest value rather than at zero.",
          )
          .optional(),
      })
      .describe(
        "A chart of series of values along labels. A person can also read it as a table.",
      ),
    { mixins: [] },
  ),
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
  key: z.string().describe("The key of the values of the column in the rows."),
  label: z.string().describe("The heading of the column."),
  kind: z
    .enum(["text", "number", "badge", "bar", "delta", "mono"])
    .describe(
      "How the cells show: text; number, written as format says; badge, toned as tones says; bar, a share from 0 to 1; delta, a change, as a share, 0.12 for 12%, unless format says otherwise; or mono, for code.",
    )
    .optional(),
  tones: z
    .record(z.string(), ToneSchema)
    .describe(
      "For a badge column, the tone of each value: {value: neutral, info, good, warn, bad or dusk}.",
    )
    .optional(),
  better: z
    .enum(["up", "down"])
    .describe(
      "For a delta column, which way of a change is good: up or down. Defaults to up.",
    )
    .optional(),
  ...HowSchema,
});

const TableApi = {
  name: "Table",
  schema: spec(
    z
      .object({
        columns: z.array(ColumnSchema).describe("The columns, in order."),
        rows: dynamicValue(
          "The rows: [{key: value}], with the keys of the columns.",
        ),
        rowKey: z
          .string()
          .describe(
            "The column whose value names a row. Defaults to the first column.",
          )
          .optional(),
        action: CommonSchemas.Action.describe(
          "REF:#/$defs/Action|What the button of each row does. Its context also gets row, the name of the row: its value of rowKey.",
        ).optional(),
        actionLabel: z
          .string()
          .describe("The label of the button of each row. Defaults to Open.")
          .optional(),
        shown: z
          .number()
          .describe(
            "How many rows show before a person asks for the rest. Defaults to 8.",
          )
          .optional(),
      })
      .describe(
        "A table of rows, which a person can sort by a column, with a button on each row if it has an action.",
      ),
    { mixins: [] },
  ),
};

type Row = Record<string, unknown>;

const Table = createComponentImplementation(TableApi, ({ props, context }) => {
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
  // A row's button sends the row's name with the action's context, and
  // names it in the person's message unless the agent gave one. The action
  // is resolved against the data model before it is sent, as A2UI does with
  // a button's action.
  const act = async (name: string) => {
    const { event } = context.componentModel.properties.action as {
      event?: { context?: Record<string, unknown>; userMessage?: unknown };
    };
    if (!event) return props.action?.();
    const resolved = await context.dataContext.resolveAction(
      {
        event: {
          ...event,
          context: { row: name, ...event.context },
          userMessage:
            event.userMessage ?? `${props.actionLabel ?? "Open"} ${name}`,
        },
      },
      { userActivation: true },
    );
    if (resolved !== undefined) {
      await context.dispatchAction(resolved as Record<string, unknown>);
    }
  };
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
            {props.action && <th className="a2-act" />}
          </tr>
        </thead>
        <tbody>
          {visible.map((row, index) => {
            const name = String(row[key] ?? index);
            return (
              <tr key={name + index}>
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
                      onClick={() => void act(name)}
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
  schema: spec(
    z
      .object({
        value: dynamicNumber("How far, from 0 to 1."),
        label: dynamicString("What makes progress.").optional(),
        caption: dynamicString("A note under the bar.").optional(),
        tone: dynamicString(
          "The color of the bar: info, good, warn or bad. Defaults to good once it is full and info before.",
        ).optional(),
      })
      .describe("A bar of how far something has come."),
    { mixins: [] },
  ),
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
  schema: spec(
    z
      .object({
        items: dynamicValue(
          'What happened, oldest first: [{"title": text, "time"?: text, "text"?: text, "tone"?: neutral, info, good, warn, bad or dusk}].',
        ),
      })
      .describe("What happened, in order, with when."),
    { mixins: [] },
  ),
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
  schema: spec(
    z
      .object({
        items: dynamicValue(
          'Values with their labels, such as the details of a record: [{"label": text, "value": text or number, "mono"?: true for code}].',
        ),
        columns: z
          .number()
          .describe("How many columns the values are laid out in.")
          .optional(),
      })
      .describe("Values with their labels, side by side."),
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
      className="a2-kv"
      style={{
        gridTemplateColumns: `repeat(${props.columns ?? 2}, minmax(0, 1fr))`,
      }}
    >
      {items.map((item) => (
        <div key={item.label}>
          <dt>{item.label}</dt>
          <dd className={cls(item.mono && "mono")}>
            {typeof item.value === "number"
              ? show(item.value)
              : String(item.value)}
          </dd>
        </div>
      ))}
    </dl>
  );
});

// ---- Code --------------------------------------------------------------------

const CodeApi = {
  name: "Code",
  schema: spec(
    z
      .object({
        code: dynamicString("The code, or another preformatted text."),
        language: z
          .string()
          .describe("The language of the code, such as sql or python.")
          .optional(),
        title: dynamicString(
          "The title, such as the name of a file.",
        ).optional(),
      })
      .describe("A block of code, which a person can copy."),
    { mixins: [] },
  ),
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
  schema: spec(
    z
      .object({
        text: dynamicString("What the notice says, in Markdown."),
        title: dynamicString("The title of the notice.").optional(),
        tone: z
          .enum(["info", "good", "warn", "bad", "wait"])
          .describe("The color and icon of the notice. Defaults to info.")
          .optional(),
        icon: z
          .string()
          .describe("The name of an icon in place of that of the tone.")
          .optional(),
      })
      .describe("A note that stands out, such as a warning or a success."),
    { mixins: [] },
  ),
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
