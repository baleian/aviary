import {
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
  useState,
} from "react";
import { cls } from "../lib/cls.ts";
import { type How, show, ticks, useWidth } from "./numbers.ts";

// What the data components draw: charts with their legends and tables, a
// figure's sparkline, and table cells. Series take the colors of the
// categorical palette in a fixed order.

// A table column. kind sets how its cells show: as text, a number, a badge
// in the tone that tones maps its value to, a bar of a fraction from 0 to 1,
// a change that is good in the direction of better, or code.
export interface Column extends How {
  key: string;
  label: string;
  kind?: "text" | "number" | "badge" | "bar" | "delta" | "mono";
  tones?: Record<string, string>;
  better?: "up" | "down";
}

export function Spark({ values }: { values: number[] }) {
  if (values.length < 2) return null;
  const height = 28;
  const low = Math.min(...values);
  const high = Math.max(...values);
  const x = (index: number) => (index / (values.length - 1)) * 100;
  const y = (value: number) =>
    4 + (1 - (value - low) / (high - low || 1)) * (height - 8);
  const line = values
    .map((value, index) => `${x(index)},${y(value)}`)
    .join(" ");
  // The line stretches with the tile, and the dot of the last value does not.
  return (
    <span className="a2-spark" aria-hidden>
      <svg viewBox={`0 0 100 ${height}`} preserveAspectRatio="none">
        <polyline points={line} />
      </svg>
      <i style={{ top: y(values.at(-1)!) }} />
    </span>
  );
}

export interface Series {
  name: string;
  values: number[];
}
export interface Mark {
  at: number;
  label: string;
}

const SLOTS = 8;
const slot = (index: number) => `s${(index % SLOTS) + 1}`;

interface Tip {
  x: number;
  y: number;
  title: string;
  rows: { name: string; value: string; slot: string; key: "line" | "box" }[];
}

function Tooltip({ tip, width }: { tip: Tip | null; width: number }) {
  if (!tip) return null;
  const flip = tip.x > width - 160;
  return (
    <div
      className="a2-tip"
      style={{
        left: tip.x,
        top: tip.y,
        transform: flip
          ? "translate(calc(-100% - 12px), 0)"
          : "translate(12px, 0)",
      }}
      role="status"
    >
      <span className="a2-tip-t">{tip.title}</span>
      {tip.rows.map((row) => (
        <span key={row.name} className="a2-tip-r">
          <i className={cls(row.slot, row.key)} />
          <b>{row.value}</b>
          <span>{row.name}</span>
        </span>
      ))}
    </div>
  );
}

export function Legend({
  series,
  swatch,
}: {
  series: Series[];
  swatch: "line" | "box";
}) {
  if (series.length < 2) return null;
  return (
    <div className="a2-legend">
      {series.map((each, index) => (
        <span key={each.name}>
          <i className={cls(slot(index), swatch)} />
          {each.name}
        </span>
      ))}
    </div>
  );
}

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
    <div className="a2-table-w">
      <table className="a2-table">
        <thead>
          <tr>
            <th />
            {series.map((each) => (
              <th key={each.name} className="num">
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
                <td key={each.name} className="num">
                  {show(each.values[index], how)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

// The room above, right of and below the plot, for the labels at its edges.
// Plot sizes the room on the left to the widest axis value.
const PAD = { top: 14, right: 14, bottom: 28 };

// bar returns the path of a bar whose data end is rounded and whose baseline
// end is square.
function bar(x: number, y: number, w: number, h: number, up = true): string {
  if (h <= 0) return "";
  const r = Math.min(4, w / 2, h);
  if (!up) {
    // A horizontal bar, rounded at its right end.
    return `M${x},${y}H${x + w - r}Q${x + w},${y} ${x + w},${y + r}V${y + h - r}Q${x + w},${y + h} ${x + w - r},${y + h}H${x}Z`;
  }
  return `M${x},${y + h}V${y + r}Q${x},${y} ${x + r},${y}H${x + w - r}Q${x + w},${y} ${x + w},${y + r}V${y + h}Z`;
}

export function Plot({
  kind,
  labels,
  series,
  marks,
  how,
  height,
  fit,
  width,
}: {
  kind: "line" | "area" | "bar" | "stacked";
  labels: string[];
  series: Series[];
  marks: Mark[];
  how: How;
  height: number;
  fit: boolean;
  width: number;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const count = Math.max(
    labels.length,
    ...series.map((each) => each.values.length),
  );
  const stacked = kind === "stacked";
  const totals = Array.from({ length: count }, (_, index) =>
    series.reduce((sum, each) => sum + (each.values[index] ?? 0), 0),
  );
  const all = stacked ? totals : series.flatMap((each) => each.values);
  const high = Math.max(...all, 0);
  const low = fit ? Math.min(...all) : Math.min(0, ...all);
  const scale = ticks(low, high);
  const top = scale.at(-1)!;
  const bottom = scale[0];
  const axis = Math.max(...scale.map((value) => show(value, how, true).length));
  const left = 10 + axis * 6.6;
  const plotW = Math.max(40, width - left - PAD.right);
  const plotH = height - PAD.top - PAD.bottom;
  const y = (value: number) =>
    PAD.top + plotH - ((value - bottom) / (top - bottom || 1)) * plotH;
  const columns = kind === "bar" || stacked;
  const band = plotW / Math.max(count, 1);
  const x = (index: number) =>
    columns
      ? left + band * (index + 0.5)
      : left + (count > 1 ? (index / (count - 1)) * plotW : plotW / 2);
  // As many category labels as fit side by side.
  const every = Math.max(1, Math.ceil((count * 64) / plotW));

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

  const tip: Tip | null =
    hover == null
      ? null
      : {
          x: x(hover),
          y: PAD.top,
          title: labels[hover] ?? String(hover + 1),
          rows: series.map((each, index) => ({
            name: each.name,
            value: show(each.values[hover], how),
            slot: slot(index),
            key: columns ? "box" : "line",
          })),
        };
  if (tip && stacked && series.length > 1) {
    tip.rows.push({
      name: "Total",
      value: show(totals[hover!], how),
      slot: "none",
      key: "box",
    });
  }

  const ends: ReactNode[] = [];
  if (!columns && series.length <= 4) {
    // The last value of each line, unless it would sit on another's.
    const taken: number[] = [];
    series.forEach((each) => {
      const last = each.values.length - 1;
      if (last < 0) return;
      const at = y(each.values[last]);
      if (taken.some((other) => Math.abs(other - at) < 13)) return;
      taken.push(at);
      ends.push(
        <text key={each.name} className="a2-end" x={x(last) + 8} y={at + 4}>
          {show(each.values[last], how, true)}
        </text>,
      );
    });
  }

  const marks2 = marks.filter((mark) => mark.at >= 0 && mark.at < count);
  const groupW = (n: number) =>
    Math.min(24, Math.max(3, (band * 0.68 - 2 * (n - 1)) / n));
  return (
    <div className="a2-plot" style={{ height }}>
      <svg
        width={width}
        height={height}
        role="img"
        tabIndex={0}
        onKeyDown={key}
        onBlur={() => setHover(null)}
      >
        {scale.map((value) => (
          <g key={value}>
            <line
              className={cls("a2-grid", value === 0 && "zero")}
              x1={left}
              x2={left + plotW}
              y1={y(value)}
              y2={y(value)}
            />
            <text
              className="a2-axis"
              x={left - 8}
              y={y(value) + 4}
              textAnchor="end"
            >
              {show(value, how, true)}
            </text>
          </g>
        ))}
        {labels.map((label, index) =>
          index % every === 0 || index === count - 1 ? (
            index === count - 1 &&
            index % every !== 0 &&
            count - 1 - (index - (index % every)) < every / 2 ? null : (
              <text
                key={index}
                className="a2-axis"
                x={x(index)}
                y={height - 8}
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
            )
          ) : null,
        )}
        {marks2.map((mark) => (
          <g key={mark.at + mark.label} className="a2-mark">
            <line
              x1={x(mark.at)}
              x2={x(mark.at)}
              y1={PAD.top}
              y2={PAD.top + plotH}
            />
            <text x={x(mark.at) + 6} y={PAD.top + 10}>
              {mark.label}
            </text>
          </g>
        ))}
        {columns &&
          Array.from({ length: count }, (_, index) => {
            const dim = hover != null && hover !== index;
            if (stacked) {
              const w = Math.min(24, band * 0.62);
              let base = 0;
              const parts = series.map((each, s) => {
                const value = each.values[index] ?? 0;
                const from = y(base);
                base += value;
                const to = y(base);
                const last =
                  s === series.length - 1 ||
                  series.slice(s + 1).every((other) => !other.values[index]);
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
                <g key={index} className={cls("a2-bars", dim && "dim")}>
                  {parts}
                </g>
              );
            }
            const w = groupW(series.length);
            const start =
              x(index) - (series.length * w + 2 * (series.length - 1)) / 2;
            return (
              <g key={index} className={cls("a2-bars", dim && "dim")}>
                {series.map((each, s) => {
                  const value = each.values[index] ?? 0;
                  const zero = y(Math.max(0, bottom));
                  return (
                    <path
                      key={each.name}
                      className={slot(s)}
                      d={bar(start + s * (w + 2), y(value), w, zero - y(value))}
                    />
                  );
                })}
              </g>
            );
          })}
        {!columns &&
          series.map((each, s) => {
            const points = each.values.map(
              (value, index) => [x(index), y(value)] as const,
            );
            if (!points.length) return null;
            const line = points
              .map(([px, py], index) => `${index ? "L" : "M"}${px},${py}`)
              .join("");
            const zero = y(Math.max(bottom, 0));
            const last = points.at(-1)!;
            return (
              <g key={each.name} className={slot(s)}>
                {kind === "area" && (
                  <path
                    className="a2-area"
                    d={`${line}L${last[0]},${zero}L${points[0][0]},${zero}Z`}
                  />
                )}
                <path className="a2-line" d={line} />
                <circle className="a2-dot" cx={last[0]} cy={last[1]} r="4" />
              </g>
            );
          })}
        {ends}
        {hover != null && !columns && (
          <g className="a2-cross">
            <line
              x1={x(hover)}
              x2={x(hover)}
              y1={PAD.top}
              y2={PAD.top + plotH}
            />
            {series.map((each, s) =>
              each.values[hover] == null ? null : (
                <circle
                  key={each.name}
                  className={cls("a2-dot", slot(s))}
                  cx={x(hover)}
                  cy={y(each.values[hover])}
                  r="4"
                />
              ),
            )}
          </g>
        )}
        <rect
          className="a2-hit"
          x={left}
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
  const high = Math.max(...values, 0) || 1;
  return (
    <div className="a2-ranked" role="list">
      {labels.map((label, index) => (
        <div key={label + index} className="a2-rank" role="listitem">
          <span className="a2-rank-l" title={label}>
            {label}
          </span>
          <span className="a2-rank-b">
            <svg
              width="100%"
              height="18"
              preserveAspectRatio="none"
              viewBox="0 0 100 18"
              aria-hidden
            >
              <path
                className="s1"
                d={bar(
                  0,
                  0,
                  Math.max(0.6, (values[index] / high) * 100),
                  18,
                  false,
                )}
              />
            </svg>
          </span>
          <b className="a2-rank-v">{show(values[index], how)}</b>
        </div>
      ))}
    </div>
  );
}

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
  const room = width - 2 * (values.length - 1);
  // Each part begins where the one before it ends, after a gap.
  const parts = values.map((value, index) => {
    const share = Math.max(0, value) / total;
    const before = values
      .slice(0, index)
      .reduce((sum, other) => sum + (Math.max(0, other) / total) * room + 2, 0);
    return { value, index, share, left: before, width: share * room };
  });
  return (
    <div className="a2-segs-w">
      <div ref={ref} className="a2-segs" onPointerLeave={() => setHover(null)}>
        {parts.map((part) => {
          const { left, width: w } = part;
          if (w <= 0) return null;
          const text = show(part.share, { format: "percent", decimals: 0 });
          return (
            <span
              key={part.index}
              className={cls(
                "a2-seg",
                slot(part.index),
                hover != null && hover !== part.index && "dim",
              )}
              style={{ left, width: w }}
              tabIndex={0}
              aria-label={`${labels[part.index]}: ${show(part.value, how)}, ${text}`}
              onPointerEnter={() => setHover(part.index)}
              onFocus={() => setHover(part.index)}
              onBlur={() => setHover(null)}
            >
              {w > text.length * 7.5 + 14 && <span>{text}</span>}
            </span>
          );
        })}
        {hover != null && (
          <Tooltip
            width={width}
            tip={{
              x: Math.min(
                width - 10,
                parts[hover].left + parts[hover].width / 2,
              ),
              y: 34,
              title: labels[hover],
              rows: [
                {
                  name: show(parts[hover].share, { format: "percent" }),
                  value: show(values[hover], how),
                  slot: slot(hover),
                  key: "box",
                },
              ],
            }}
          />
        )}
      </div>
      <div className="a2-legend">
        {labels.map((label, index) => (
          <span key={label + index}>
            <i className={cls(slot(index), "box")} />
            {label}
          </span>
        ))}
      </div>
    </div>
  );
}

// How many steps the sequential ramp has, from the faintest to the
// strongest.
const STEPS = 7;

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
  const all = rows.flatMap((row) => row.values);
  const low = Math.min(...all);
  const high = Math.max(...all);
  const step = (value: number) =>
    Math.min(
      STEPS,
      1 + Math.floor(((value - low) / (high - low || 1)) * STEPS),
    );
  return (
    <div className="a2-heat-w">
      <div
        className="a2-heat"
        style={{
          gridTemplateColumns: `auto repeat(${labels.length}, minmax(0, 1fr))`,
        }}
        onPointerLeave={() => setHover(null)}
      >
        <span />
        {labels.map((label, index) => (
          <span key={label + index} className="a2-heat-x">
            {index % Math.ceil(labels.length / 12) === 0 ? label : ""}
          </span>
        ))}
        {rows.map((row, r) => (
          <div
            key={row.name}
            className="a2-heat-r"
            style={{ display: "contents" }}
          >
            <span className="a2-heat-y">{row.name}</span>
            {row.values.map((value, c) => (
              <span
                key={c}
                className={cls(
                  `q${step(value)}`,
                  hover && (hover[0] !== r || hover[1] !== c) && "dim",
                )}
                tabIndex={-1}
                onPointerEnter={() => setHover([r, c])}
                title={`${row.name} · ${labels[c]}: ${show(value, how)}`}
              />
            ))}
          </div>
        ))}
      </div>
      <div className="a2-scale">
        <span>{show(low, how, true)}</span>
        {Array.from({ length: STEPS }, (_, index) => (
          <i key={index} className={`q${index + 1}`} />
        ))}
        <span>{show(high, how, true)}</span>
        {hover && (
          <b className="a2-heat-now">
            {rows[hover[0]].name} · {labels[hover[1]]}:{" "}
            {show(rows[hover[0]].values[hover[1]], how)}
          </b>
        )}
      </div>
    </div>
  );
}

export function Cell({ column, value }: { column: Column; value: unknown }) {
  const kind = column.kind ?? (typeof value === "number" ? "number" : "text");
  if (value == null || value === "") return <span className="a2-none">–</span>;
  switch (kind) {
    case "number":
      return <>{show(Number(value), column)}</>;
    case "badge":
      return (
        <span
          className={cls(
            "a2-badge",
            `t-${column.tones?.[String(value)] ?? "neutral"}`,
          )}
        >
          {String(value)}
        </span>
      );
    case "bar": {
      const share = Math.max(0, Math.min(1, Number(value)));
      return (
        <span className="a2-cell-bar">
          <b>
            <i style={{ width: `${share * 100}%` }} />
          </b>
          <span>
            {show(share, { format: "percent", decimals: share < 0.1 ? 1 : 0 })}
          </span>
        </span>
      );
    }
    case "delta": {
      const number = Number(value);
      const good = number > 0 === ((column.better ?? "up") === "up");
      return (
        <span
          className={cls(
            "a2-delta",
            number === 0 ? "flat" : good ? "good" : "bad",
          )}
        >
          {number > 0 ? "+" : number < 0 ? "−" : ""}
          {show(Math.abs(number), {
            ...column,
            format: column.format ?? "percent",
          })}
        </span>
      );
    }
    case "mono":
      return <code>{String(value)}</code>;
    default:
      return <>{String(value)}</>;
  }
}
