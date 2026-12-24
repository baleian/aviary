import { type CSSProperties, useId } from "react";
import { Bird } from "../../ui/Bird.tsx";
import { Mark } from "../../ui/Mark.tsx";
import {
  called,
  colors,
  groundOf,
  type Plumage,
  plumageOf,
  species,
} from "../../ui/plumage.ts";
import styles from "./BirdPicker.module.css";

// The colors that a bird comes in, its own first.
const looksOf = (bird: string) =>
  Array.from({ length: colors }, (_, turned) =>
    turned > 0 ? `${bird}/${turned}` : bird,
  );

// The birds that an agent can be, and the colors of the one that is picked.
// worn has the looks of the other agents of the space, each with who wears
// it: a bird that one of them is comes in the first colors that none has.
export function BirdPicker({
  picked,
  worn,
  onPick,
}: {
  picked?: Plumage;
  worn: ReadonlyMap<string, string>;
  onPick: (look: string) => void;
}) {
  const group = useId();
  const offered = (bird: string) =>
    picked?.bird === bird
      ? picked.look
      : (looksOf(bird).find((look) => !worn.has(look)) ?? bird);
  return (
    <div className={styles.picker}>
      <div className={styles.birds} role="radiogroup" aria-label="Bird">
        {species.map((bird) => {
          const look = offered(bird);
          return (
            <label
              key={bird}
              title={called(bird)}
              style={
                { "--ground": groundOf(plumageOf(look)!) } as CSSProperties
              }
            >
              <input
                type="radio"
                name={`${group}bird`}
                aria-label={called(bird)}
                checked={picked?.bird === bird}
                onChange={() => onPick(look)}
              />
              <Bird look={look} size={38} />
            </label>
          );
        })}
      </div>
      {picked && (
        <div className={styles.colors} role="radiogroup" aria-label="Colors">
          {looksOf(picked.bird).map((look, turned) => {
            const by = worn.get(look);
            const name = `${turned === 0 ? "Its own colors" : `Colors ${turned + 1}`}${by ? `, worn by ${by}` : ""}`;
            return (
              <label key={look} title={name} data-worn={!!by || undefined}>
                <input
                  type="radio"
                  name={`${group}colors`}
                  aria-label={name}
                  checked={picked.look === look}
                  onChange={() => onPick(look)}
                />
                <Mark look={look} size={18} />
              </label>
            );
          })}
        </div>
      )}
    </div>
  );
}
