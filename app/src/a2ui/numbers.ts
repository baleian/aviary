import { useLayoutEffect, useRef, useState } from "react";
import { z } from "zod";

// How the components that show data write numbers, and measure their own
// width.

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
  format: FormatSchema,
  unit: z.string().optional(),
  currency: z.string().optional(),
  decimals: z.number().optional(),
};

// show writes a number as how says. compact shortens a large one, as on an
// axis: 12.9K, $4.2M.
export function show(value: number, how: How = {}, compact = false): string {
  if (!Number.isFinite(value)) return "–";
  const big = compact && Math.abs(value) >= 10000;
  // Intl throws at more decimals than it can write, and at a currency that
  // is not a code.
  const decimals =
    how.decimals != null && how.decimals >= 0 && how.decimals <= 20
      ? how.decimals
      : undefined;
  const options: Intl.NumberFormatOptions = {
    notation: big ? "compact" : "standard",
    maximumFractionDigits: decimals ?? (big ? 1 : Math.abs(value) < 10 ? 2 : 1),
  };
  switch (how.format) {
    case "percent":
      return new Intl.NumberFormat("en-US", {
        style: "percent",
        maximumFractionDigits: decimals ?? 1,
      }).format(value);
    case "currency": {
      const currency = how.currency ?? "USD";
      const written = {
        ...options,
        maximumFractionDigits: decimals ?? (big ? 1 : 0),
      };
      return /^[a-z]{3}$/i.test(currency)
        ? new Intl.NumberFormat("en-US", {
            ...written,
            style: "currency",
            currency,
          }).format(value)
        : `${new Intl.NumberFormat("en-US", written).format(value)} ${currency}`;
    }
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

// signed writes a change with its sign: +12%, −3.
export function signed(text: string, value: number): string {
  return value > 0 ? `+${text}` : value < 0 ? `−${text}` : text;
}

// ticks returns round values from low or below to high or above, in about
// count equal steps.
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

// useWidth returns a ref and the element's width, or fallback until it is
// measured.
export function useWidth(fallback: number) {
  const ref = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    const node = ref.current;
    if (!node) return;
    setWidth(node.clientWidth);
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => {
      if (entry) setWidth(Math.round(entry.contentRect.width));
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, []);
  return [ref, width || fallback] as const;
}
