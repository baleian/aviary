import { useMemo } from "react";
import type { Block } from "../../../client/api.ts";
import { useApi } from "../../../shell/queries.ts";
import { Carried } from "../files/Carried.tsx";
import { NotKept } from "../files/NotKept.tsx";
import { given, lostIn } from "../files/shown.ts";
import styles from "./TurnView.module.css";

// What the agent gave that is not text: what it gave whole, as a picture,
// a card each, and what it only says the place of, by its name. of tells
// the pieces from those of other items.
export function Given({ pieces, of }: { pieces: Block[]; of: string }) {
  const api = useApi();
  const files = useMemo(
    () =>
      pieces.flatMap(
        (piece, index) => given(api, piece, `${of}:${index}`) ?? [],
      ),
    [api, pieces, of],
  );
  const named = pieces.filter(
    (piece) => !piece.dropped && !given(api, piece, ""),
  );
  return (
    <>
      {files.length > 0 && <Carried files={files} side="start" />}
      <NotKept files={lostIn(pieces)} />
      {named.map((piece, index) => {
        const name = piece.title || piece.name || piece.uri || piece.type;
        return (
          <p key={index} className={styles.state}>
            {piece.uri && /^https?:/.test(piece.uri) ? (
              <a href={piece.uri} target="_blank" rel="noreferrer">
                {name}
              </a>
            ) : (
              name
            )}
          </p>
        );
      })}
    </>
  );
}
