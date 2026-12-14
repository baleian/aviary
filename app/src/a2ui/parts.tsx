import { Image as Picture } from "lucide-react";
import { Icon as Glyph } from "../ui/Icon.tsx";
import styles from "./surface.module.css";

// What stands in for a picture, a video or a sound that is not loaded.
export function Missing({
  what,
  variant,
}: {
  what?: string;
  variant?: string;
}) {
  return (
    <div className={styles.missing} data-variant={variant}>
      <Glyph glyph={Picture} />
      {what && <span>{what}</span>}
    </div>
  );
}

// The first of what is wrong with an input, once a person has left it.
export function Wrong({
  shown,
  errors,
}: {
  shown: boolean;
  errors?: string[];
}) {
  if (!shown || !errors?.length) return null;
  return (
    <span className={styles.wrong} role="alert">
      {errors[0]}
    </span>
  );
}

// A word with a dot of its tone: how something is.
export function Word({ text, tone }: { text: string; tone?: string }) {
  return (
    <span className={styles.badge} data-tone={tone || "neutral"}>
      <i />
      {text}
    </span>
  );
}
