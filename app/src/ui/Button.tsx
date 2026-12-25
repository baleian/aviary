import type { ComponentProps } from "react";
import { looks, type Tone } from "./looks.ts";

// A button with a name. The one that does what a person most likely means
// is in the primary tone, one that does what cannot be taken back in the
// tone of danger, and one that matters least is quiet. A small one goes in
// a head or a row.
export function Button({
  tone,
  small,
  ...props
}: ComponentProps<"button"> & { tone?: Tone; small?: boolean }) {
  return <button type="button" {...props} {...looks(tone, small)} />;
}
