import type { SVGProps } from "react";
import type { IconName, SymbolName } from "./icons.ts";

// Icon renders an icon from the sprite. className adds classes, such as
// "lg" for a larger icon.
export function Icon({
  name,
  className,
}: {
  name: IconName;
  className?: string;
}) {
  return (
    <svg className={className ? `i ${className}` : "i"} aria-hidden="true">
      <use href={`#i-${name}`} />
    </svg>
  );
}

// Use renders another symbol from the sprite, such as the wordmark.
export function Use({
  symbol,
  ...props
}: { symbol: SymbolName } & SVGProps<SVGSVGElement>) {
  return (
    <svg aria-hidden="true" {...props}>
      <use href={`#${symbol}`} />
    </svg>
  );
}
