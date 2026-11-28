import { useLayoutEffect, useRef, useState } from "react";
import { z } from "zod";

// How the data components format numbers, and measure their own width.

export const FormatSchema = z
  .enum(["number", "percent", "currency", "duration", "bytes"])
  .optional();

export interface How {
  format?: z.infer<typeof FormatSchema>;
  unit?: string;
  currency?: string;
  decimals?: number;
}

export const HowSchema = {
  format: FormatSchema.describe(
    "How numbers are written: number, percent of a share (0.25 is 25%), currency, duration in milliseconds, or bytes. Defaults to number.",
  ),
  unit: z
    .string()
    .describe('Text after each number of the number format, such as " req/s".')
    .optional(),
  currency: z
    .string()
    .describe(
      "The ISO 4217 code of the currency format, such as EUR. Defaults to USD.",
    )
    .optional(),
  decimals: z
    .number()
    .describe("How many decimals a number may have.")
    .optional(),
};

// show formats a number as how says. compact shortens a large one, as on an
// axis: 12.9K, $4.2M.
export function show(value: number, how: How = {}, compact = false): string {
  if (!Number.isFinite(value)) return "–";
  const big = compact && Math.abs(value) >= 10000;
  const options: Intl.NumberFormatOptions = {
    notation: big ? "compact" : "standard",
    maximumFractionDigits:
      how.decimals ?? (big ? 1 : Math.abs(value) < 10 ? 2 : 1),
  };
  switch (how.format) {
    case "percent":
      return new Intl.NumberFormat("en-US", {
        style: "percent",
        maximumFractionDigits: how.decimals ?? 1,
      }).format(value);
    case "currency":
      return new Intl.NumberFormat("en-US", {
        ...options,
        style: "currency",
        currency: how.currency ?? "USD",
        maximumFractionDigits: how.decimals ?? (big ? 1 : 0),
      }).format(value);
    case "duration":
      return value < 1000
        ? `${Math.round(value)} ms`
        : value < 60000
          ? `${(value / 1000).toFixed(value < 10000 ? 1 : 0)} s`
          : `${Math.floor(value / 60000)}m ${Math.round((value % 60000) / 1000)}s`;
    case "bytes": {
      const units = ["B", "KB", "MB", "GB", "TB"];
      let at = 0;
      let size = value;
      while (Math.abs(size) >= 1024 && at < units.length - 1) {
        size /= 1024;
        at++;
      }
      return `${size.toFixed(at && size < 10 ? 1 : 0)} ${units[at]}`;
    }
    default: {
      const text = new Intl.NumberFormat("en-US", options).format(value);
      return how.unit ? `${text}${how.unit}` : text;
    }
  }
}

// ticks returns round values from below the lowest to above the highest, at
// most about count steps apart.
export function ticks(low: number, high: number, count = 4): number[] {
  const span = high - low || Math.abs(high) || 1;
  const raw = span / count;
  const size = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * size).find((s) => s >= raw)!;
  const first = Math.floor(low / step) * step;
  const last = Math.ceil(high / step) * step;
  const out: number[] = [];
  for (let value = first; value <= last + step / 2; value += step) {
    out.push(Number(value.toFixed(10)));
  }
  return out;
}

export const numbers = (value: unknown): number[] =>
  Array.isArray(value) ? value.map((each) => Number(each)) : [];
export const texts = (value: unknown): string[] =>
  Array.isArray(value) ? value.map((each) => String(each)) : [];

// useWidth returns a ref and the element's current width, or fallback until
// it is measured.
export function useWidth(fallback: number) {
  const ref = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    const node = ref.current;
    if (!node) return;
    setWidth(node.clientWidth);
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) =>
      setWidth(Math.round(entry.contentRect.width)),
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, []);
  return [ref, width || fallback] as const;
}
