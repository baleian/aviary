import { createContext, useContext } from "react";
import type { Shown } from "./shown.ts";

// Where a conversation shows a picture, or may once what is there is read,
// which goes on by itself or is begun by read. again tells that the same
// picture shows before it too.
export interface Spot {
  element: Element;
  has: Shown | { coming: true; read: () => unknown };
  again?: boolean;
}

// The pictures of a conversation, by where they show.
export class Album {
  readonly #spots = new Set<Spot>();
  readonly #watching = new Set<() => void>();
  #changes = 0;

  // Has the spot until what it returns is called.
  readonly put = (spot: Spot) => {
    this.#spots.add(spot);
    this.#changed();
    return () => {
      this.#spots.delete(spot);
      this.#changed();
    };
  };

  readonly watch = (told: () => void) => {
    this.#watching.add(told);
    return () => void this.#watching.delete(told);
  };

  readonly changes = () => this.#changes;

  // The spots in the order in which the page has them, each picture once,
  // unless the one that is open is one that shows again.
  ordered(open: Shown): Spot[] {
    return [...this.#spots]
      .filter(({ has, again }) => !again || has === open)
      .sort((one, other) =>
        one.element.compareDocumentPosition(other.element) &
        Node.DOCUMENT_POSITION_FOLLOWING
          ? -1
          : 1,
      );
  }

  #changed() {
    this.#changes++;
    for (const told of this.#watching) told();
  }
}

export const AlbumContext = createContext<{
  put: Album["put"];
  // Opens the picture over the window.
  open: (file: Shown) => void;
} | null>(null);

export function useAlbum() {
  const album = useContext(AlbumContext);
  if (!album) throw new Error("no album above this component");
  return album;
}
