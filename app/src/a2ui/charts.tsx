import {
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
  useId,
  useState,
} from "react";
import { type How, show, ticks, useWidth } from "./numbers.ts";
import { slot } from "./palette.ts";
import styles from "./surface.module.css";

// What the components that show data draw: charts with their legends,
// tooltips and tables, a figure's sparkline, and the cells of a table.
// Series take the colors of the categorical palette in a fixed order; text
// keeps the inks, and a mark beside it carries the color.

export interface Series {
  name: string;
  values: number[];
}

export interface Mark {
  at: number;
  label: string;
}

// spark draws recent values as a small line, its last value marked.
export function Spark({ values }: { values: number[] }) {
  if (values.length < 2) return null;
  const width = 100;
  const height = 28;
  const low = Math.min(...values);
  const high = Math.max(...values);
  const x = (index: number) => (index / (values.length - 1)) * width;
  const y = (value: number) =>
    3 + (1 - (value - low) / (high - low || 1)) * (height - 6);
  const line = values.map((value, index) => `${x(index)},${y(value)}`);
  // The line stretches with its tile, and the dot of the last value does
  // not.
  return (
    <span className={styles.spark} aria-hidden>
      <svg viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none">
        <polyline points={line.join(" ")} />
      </svg>
      <i style={{ top: y(values.at(-1)!) }} />
    </span>
  );
}

// A readout of the values at one place of a chart: each value leads, and
// the name of its series follows, keyed by a stroke of its color.
interface Readout {
  x: number;
  y: number;
  title: string;
  rows: { name: string; value: string; slot?: string }[];
}

function Tooltip({ tip, width }: { tip: Readout | null; width: number }) {
  if (!tip) return null;
  const flip = tip.x > width - 180;
  return (
    <div
      className={styles.tip}
      style={{
        left: tip.x,
        top: tip.y,
        transform: flip
          ? "translate(calc(-100% - 12px), 0)"
          : "translate(12px, 0)",
      }}
      role="status"
    >
      <span className={styles.tipTitle}>{tip.title}</span>
      {tip.rows.map((row) => (
        <span key={row.name} className={styles.tipRow}>
          {row.slot ? <i className={row.slot} /> : <i />}
          <b>{row.value}</b>
          <span>{row.name}</span>
        </span>
      ))}
    </div>
  );
}

// legend names the series, each beside a key in its color: a line for a
// line, a block for what fills. With last, each also says its last value.
export function Legend({
  series,
  swatch,
  how,
  last,
}: {
  series: Series[];
  swatch: "line" | "block";
  how?: How;
  last?: boolean;
}) {
  return (
    <div className={styles.legend}>
      {series.map((each, index) => {
        const value = each.values.at(-1);
        return (
          <span key={each.name}>
            <i className={slot(index)} data-key={swatch} />
            {each.name}
            {last && value != null && <b>{show(value, how)}</b>}
          </span>
        );
      })}
    </div>
  );
}

// The values of a chart as a table, which a person can read without the
// chart.
export function DataTable({
  labels,
  series,
  how,
}: {
  labels: string[];
  series: Series[];
  how: How;
}) {
  return (
    <div className={styles.tableBox}>
      <table className={styles.table}>
        <thead>
          <tr>
            <th />
            {series.map((each) => (
              <th key={each.name} data-number>
                {each.name}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {labels.map((label, index) => (
            <tr key={label + index}>
              <th scope="row">{label}</th>
              {series.map((each) => (
                <td key={each.name} data-number>
                  {show(each.values[index] ?? NaN, how)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

// The room above and below the plot for its labels, and on the right for
// the axis, which Plot sizes to the widest value.
const PAD = { top: 10, bottom: 26, left: 2 };

// bar returns the path of a bar whose data end is rounded and whose baseline
// end is square: up for a column, or else a bar along the axis.
function bar(x: number, y: number, w: number, h: number, up = true): string {
  if (h <= 0 || w <= 0) return "";
  const r = Math.min(4, w / 2, h / 2);
  if (!up) {
    return `M${x},${y}H${x + w - r}Q${x + w},${y} ${x + w},${y + r}V${y + h - r}Q${x + w},${y + h} ${x + w - r},${y + h}H${x}Z`;
  }
  return `M${x},${y + h}V${y + r}Q${x},${y} ${x + r},${y}H${x + w - r}Q${x + w},${y} ${x + w},${y + r}V${y + h}Z`;
}

// Plot draws series along labels: as lines, as areas, as columns side by
// side, or as stacked columns. A person moves along it with the pointer or
// the arrow keys, and reads every series' value at that place.
export function Plot({
  kind,
  labels,
  series,
  marks,
  how,
  height,
  fit,
  width,
  name,
}: {
  kind: "line" | "area" | "bar" | "stacked";
  labels: string[];
  series: Series[];
  marks: Mark[];
  how: How;
  height: number;
  fit: boolean;
  width: number;
  name?: string;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const gradient = useId();
  const count = Math.max(
    labels.length,
    ...series.map((each) => each.values.length),
  );
  const stacked = kind === "stacked";
  const totals = Array.from({ length: count }, (_, index) =>
    series.reduce((sum, each) => sum + (each.values[index] ?? 0), 0),
  );
  const all = stacked ? totals : series.flatMap((each) => each.values);
  const finite = all.filter(Number.isFinite);
  const high = Math.max(...finite, 0);
  const low =
    fit && finite.length ? Math.min(...finite) : Math.min(0, ...finite);
  const scale = ticks(low, high);
  const top = scale.at(-1)!;
  const bottom = scale[0]!;
  const axis = Math.max(...scale.map((value) => show(value, how, true).length));
  const right = 12 + axis * 7;
  const plotW = Math.max(40, width - PAD.left - right);
  const plotH = height - PAD.top - PAD.bottom;
  const y = (value: number) =>
    PAD.top + plotH - ((value - bottom) / (top - bottom || 1)) * plotH;
  const columns = kind === "bar" || stacked;
  const band = plotW / Math.max(count, 1);
  const x = (index: number) =>
    columns
      ? PAD.left + band * (index + 0.5)
      : PAD.left + (count > 1 ? (index / (count - 1)) * plotW : plotW / 2);
  // As many labels along the bottom as fit side by side.
  const every = Math.max(1, Math.ceil((count * 72) / plotW));

  const at = (event: PointerEvent<SVGRectElement>) => {
    const box = event.currentTarget.getBoundingClientRect();
    const offset = ((event.clientX - box.left) / box.width) * plotW;
    const index = columns
      ? Math.floor(offset / band)
      : Math.round((offset / plotW) * (count - 1));
    setHover(Math.max(0, Math.min(count - 1, index)));
  };
  const key = (event: KeyboardEvent<SVGSVGElement>) => {
    if (event.key === "ArrowRight")
      setHover((was) => Math.min(count - 1, (was ?? -1) + 1));
    else if (event.key === "ArrowLeft")
      setHover((was) => Math.max(0, (was ?? count) - 1));
    else if (event.key === "Escape") setHover(null);
    else return;
    event.preventDefault();
  };

  const tip: Readout | null =
    hover == null
      ? null
      : {
          x: x(hover),
          y: PAD.top,
          title: labels[hover] ?? String(hover + 1),
          rows: series.map((each, index) => ({
            name: each.name,
            value: show(each.values[hover] ?? NaN, how),
            slot: slot(index),
          })),
        };
  if (tip && stacked && series.length > 1) {
    tip.rows.push({ name: "Total", value: show(totals[hover!] ?? NaN, how) });
  }

  // The labels along the bottom: every so many, and the last, in place of
  // the one before it if the two would crowd each other.
  const shown = labels.flatMap((label, index) =>
    index % every === 0 || index === count - 1 ? [{ label, index }] : [],
  );
  const before = shown.at(-2);
  if (before && count - 1 - before.index < every) shown.splice(-2, 1);
  const groupW = (n: number) =>
    Math.min(24, Math.max(3, (band * 0.64 - 2 * (n - 1)) / n));
  const zero = y(Math.max(0, bottom));

  let drawn: ReactNode;
  if (columns) {
    drawn = Array.from({ length: count }, (_, index) => {
      const dim = hover != null && hover !== index;
      if (stacked) {
        const w = Math.min(24, band * 0.62);
        let base = 0;
        const parts = series.map((each, s) => {
          const value = Math.max(0, each.values[index] ?? 0);
          const from = y(base);
          base += value;
          const to = y(base);
          const last = series
            .slice(s + 1)
            .every((other) => !((other.values[index] ?? 0) > 0));
          // A gap of the surface between the parts of a stack.
          const h = Math.max(0, from - to - (s > 0 ? 2 : 0));
          return (
            <path
              key={each.name}
              className={slot(s)}
              d={
                last
                  ? bar(x(index) - w / 2, to, w, h)
                  : `M${x(index) - w / 2},${to}h${w}v${h}h${-w}Z`
              }
            />
          );
        });
        return (
          <g key={index} className={styles.bars} data-dim={dim || undefined}>
            {parts}
          </g>
        );
      }
      const w = groupW(series.length);
      const start =
        x(index) - (series.length * w + 2 * (series.length - 1)) / 2;
      return (
        <g key={index} className={styles.bars} data-dim={dim || undefined}>
          {series.map((each, s) => {
            const value = each.values[index] ?? 0;
            const tip = y(value);
            return (
              <path
                key={each.name}
                className={slot(s)}
                d={
                  value >= 0
                    ? bar(start + s * (w + 2), tip, w, zero - tip)
                    : `M${start + s * (w + 2)},${zero}h${w}v${tip - zero}h${-w}Z`
                }
              />
            );
          })}
        </g>
      );
    });
  } else {
    drawn = series.map((each, s) => {
      const points = each.values.flatMap((value, index) =>
        Number.isFinite(value) ? [[x(index), y(value)] as const] : [],
      );
      if (!points.length) return null;
      const line = points
        .map(([px, py], index) => `${index ? "L" : "M"}${px},${py}`)
        .join("");
      const first = points[0]!;
      const last = points.at(-1)!;
      return (
        <g key={each.name} className={slot(s)}>
          {kind === "area" && (
            <path
              className={styles.area}
              fill={`url(#${gradient}-${s})`}
              d={`${line}L${last[0]},${zero}L${first[0]},${zero}Z`}
            />
          )}
          <path className={styles.line} d={line} />
          <circle className={styles.dot} cx={last[0]} cy={last[1]} r="4" />
        </g>
      );
    });
  }

  return (
    <div className={styles.plot} style={{ height }}>
      <svg
        width={width}
        height={height}
        role="img"
        aria-label={name}
        tabIndex={0}
        onKeyDown={key}
        onBlur={() => setHover(null)}
      >
        {kind === "area" && (
          <defs>
            {series.map((each, s) => (
              <linearGradient
                key={each.name}
                id={`${gradient}-${s}`}
                className={slot(s)}
                x1="0"
                x2="0"
                y1="0"
                y2="1"
              >
                <stop offset="0" className={styles.washTop} />
                <stop offset="1" className={styles.washBottom} />
              </linearGradient>
            ))}
          </defs>
        )}
        {scale.map((value) => (
          <g key={value}>
            <line
              className={styles.grid}
              data-zero={value === 0 || undefined}
              x1={PAD.left}
              x2={PAD.left + plotW}
              y1={y(value)}
              y2={y(value)}
            />
            <text
              className={styles.axis}
              x={PAD.left + plotW + 10}
              y={y(value) + 4}
            >
              {show(value, how, true)}
            </text>
          </g>
        ))}
        {shown.map(({ label, index }) => (
          <text
            key={index}
            className={styles.axis}
            x={x(index)}
            y={height - 6}
            textAnchor={
              columns
                ? "middle"
                : index === 0
                  ? "start"
                  : index === count - 1
                    ? "end"
                    : "middle"
            }
          >
            {label}
          </text>
        ))}
        {marks
          .filter((mark) => mark.at >= 0 && mark.at < count)
          .map((mark) => (
            <g key={mark.at + mark.label} className={styles.mark}>
              <line
                x1={x(mark.at)}
                x2={x(mark.at)}
                y1={PAD.top}
                y2={PAD.top + plotH}
              />
              <text x={x(mark.at) + 6} y={PAD.top + 11}>
                {mark.label}
              </text>
            </g>
          ))}
        {drawn}
        {hover != null && !columns && (
          <g className={styles.cross}>
            <line
              x1={x(hover)}
              x2={x(hover)}
              y1={PAD.top}
              y2={PAD.top + plotH}
            />
            {series.map((each, s) =>
              Number.isFinite(each.values[hover] ?? NaN) ? (
                <circle
                  key={each.name}
                  className={`${styles.dot} ${slot(s)}`}
                  cx={x(hover)}
                  cy={y(each.values[hover]!)}
                  r="4"
                />
              ) : null,
            )}
          </g>
        )}
        <rect
          className={styles.hit}
          x={PAD.left}
          y={PAD.top}
          width={plotW}
          height={plotH}
          onPointerMove={at}
          onPointerLeave={() => setHover(null)}
        />
      </svg>
      <Tooltip tip={tip} width={width} />
    </div>
  );
}

// Ranked draws the values of the first series as bars along the axis,
// largest first, each with its label and its value at its tip.
export function Ranked({
  labels,
  series,
  how,
}: {
  labels: string[];
  series: Series[];
  how: How;
}) {
  const values = series[0]?.values ?? [];
  const order = labels
    .map((label, index) => ({ label, value: values[index] ?? 0 }))
    .sort((a, b) => b.value - a.value);
  const high = Math.max(...values, 0) || 1;
  return (
    <div className={styles.ranked} role="list">
      {order.map(({ label, value }, index) => (
        <div key={label + index} className={styles.rank} role="listitem">
          <span className={styles.rankLabel} title={label}>
            {label}
          </span>
          <span className={styles.rankBar}>
            <svg
              width="100%"
              height="16"
              preserveAspectRatio="none"
              viewBox="0 0 100 16"
              aria-hidden
            >
              <path
                className={slot(0)}
                d={bar(0, 0, Math.max(0.8, (value / high) * 100), 16, false)}
              />
            </svg>
          </span>
          <b className={styles.rankValue}>{show(value, how)}</b>
        </div>
      ))}
    </div>
  );
}

// Segments draws the parts of a whole as one tall bar, each part with its
// share inside it where the share fits, and names the parts below.
export function Segments({
  labels,
  values,
  how,
}: {
  labels: string[];
  values: number[];
  how: How;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const [ref, width] = useWidth(600);
  const total = values.reduce((sum, value) => sum + Math.max(0, value), 0) || 1;
  const room = width - 2 * Math.max(0, values.length - 1);
  // Each part begins where the one before it ends, after a gap.
  const parts: {
    value: number;
    index: number;
    share: number;
    left: number;
    width: number;
  }[] = [];
  let left = 0;
  for (const [index, value] of values.entries()) {
    const share = Math.max(0, value) / total;
    parts.push({ value, index, share, left, width: share * room });
    if (share > 0) left += share * room + 2;
  }
  return (
    <div className={styles.segmentsBox}>
      <div
        ref={ref}
        className={styles.segments}
        onPointerLeave={() => setHover(null)}
      >
        {parts.map((part) => {
          if (part.width <= 0) return null;
          const text = show(part.share, { format: "percent", decimals: 0 });
          return (
            <span
              key={part.index}
              className={`${styles.segment} ${slot(part.index)}`}
              data-dim={(hover != null && hover !== part.index) || undefined}
              style={{ left: part.left, width: part.width }}
              tabIndex={0}
              aria-label={`${labels[part.index]}: ${show(part.value, how)}, ${text}`}
              onPointerEnter={() => setHover(part.index)}
              onFocus={() => setHover(part.index)}
              onBlur={() => setHover(null)}
            >
              {part.width > text.length * 7.5 + 16 && <span>{text}</span>}
            </span>
          );
        })}
        {hover != null && parts[hover] && (
          <Tooltip
            width={width}
            tip={{
              x: Math.min(
                width - 10,
                parts[hover].left + parts[hover].width / 2,
              ),
              y: 34,
              title: labels[hover] ?? "",
              rows: [
                {
                  name: show(parts[hover].share, { format: "percent" }),
                  value: show(parts[hover].value, how),
                  slot: slot(hover),
                },
              ],
            }}
          />
        )}
      </div>
      <Legend
        series={labels.map((label) => ({ name: label, values: [] }))}
        swatch="block"
      />
    </div>
  );
}

// How many steps the ramp of a heatmap has, from the faintest to the
// strongest.
const STEPS = 7;

// Heatmap draws rows of values across labels, each value as a cell whose
// shade is its size.
export function Heatmap({
  labels,
  rows,
  how,
}: {
  labels: string[];
  rows: Series[];
  how: How;
}) {
  const [hover, setHover] = useState<[number, number] | null>(null);
  const all = rows.flatMap((row) => row.values).filter(Number.isFinite);
  const low = Math.min(...all);
  const high = Math.max(...all);
  const step = (value: number) =>
    Math.min(
      STEPS,
      1 + Math.floor(((value - low) / (high - low || 1)) * STEPS),
    );
  const every = Math.ceil(labels.length / 12);
  return (
    <div className={styles.heatBox}>
      <div
        className={styles.heat}
        style={{
          gridTemplateColumns: `auto repeat(${labels.length}, minmax(0, 1fr))`,
        }}
        onPointerLeave={() => setHover(null)}
      >
        <span />
        {labels.map((label, index) => (
          <span key={label + index} className={styles.heatX}>
            {index % every === 0 ? label : ""}
          </span>
        ))}
        {rows.map((row, r) => (
          <div key={row.name} style={{ display: "contents" }}>
            <span className={styles.heatY}>{row.name}</span>
            {row.values.map((value, c) => (
              <span
                key={c}
                className={styles.cell}
                data-step={step(value)}
                data-dim={
                  (hover && (hover[0] !== r || hover[1] !== c)) || undefined
                }
                onPointerEnter={() => setHover([r, c])}
                title={`${row.name} · ${labels[c]}: ${show(value, how)}`}
              />
            ))}
          </div>
        ))}
      </div>
      <div className={styles.scale}>
        <span>{show(low, how, true)}</span>
        {Array.from({ length: STEPS }, (_, index) => (
          <i key={index} className={styles.cell} data-step={index + 1} />
        ))}
        <span>{show(high, how, true)}</span>
        {hover && (
          <b>
            {rows[hover[0]]?.name} · {labels[hover[1]]}:{" "}
            {show(rows[hover[0]]?.values[hover[1]] ?? NaN, how)}
          </b>
        )}
      </div>
    </div>
  );
}
