import {
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { Album, AlbumContext, type Spot, useAlbum } from "./album.ts";
import type { Shown } from "./shown.ts";
import { Viewer } from "./Viewer.tsx";

const isRead = (place: Spot["has"]): place is Shown => !("coming" in place);

// What shows pictures, any of which opens over the window. From there the
// arrows go through all of them, and through those that come meanwhile.
export function Pictured({
  className,
  children,
}: {
  className?: string;
  children: ReactNode;
}) {
  const [album] = useState(() => new Album());
  const [open, setOpen] = useState<Shown>();
  const context = useMemo(() => ({ put: album.put, open: setOpen }), [album]);
  return (
    <AlbumContext value={context}>
      <div className={className}>{children}</div>
      {open && (
        <Open album={album} first={open} onClose={() => setOpen(undefined)} />
      )}
    </AlbumContext>
  );
}

// The picture that is open, the first until the person goes to another. It
// stays while what is on the way to the next one is read.
function Open({
  album,
  first,
  onClose,
}: {
  album: Album;
  first: Shown;
  onClose: () => void;
}) {
  useSyncExternalStore(album.watch, album.changes);
  const [file, setFile] = useState(first);
  const [last, setLast] = useState(0);
  const [going, setGoing] = useState<-1 | 1>();
  const all = album.ordered(file);
  const at = placeOf(file, all, last);
  if (at !== last) setLast(at);
  const next = going && all[at + going]?.has;
  if (going && (!next || isRead(next))) {
    setGoing(undefined);
    if (next) setFile(next);
  }
  useEffect(() => {
    if (!next || isRead(next)) return;
    let left = false;
    // If it cannot be read, the person may try again.
    Promise.resolve(next.read()).catch(() => left || setGoing(undefined));
    return () => {
      left = true;
    };
  }, [next]);
  const here = all[at];
  const beside = all.filter(
    ({ element, has }) =>
      here && isRead(has) && turnOf(element) === turnOf(here.element),
  );
  return (
    <Viewer
      file={file}
      among={[here ? beside.indexOf(here) + 1 : 0, beside.length]}
      saves
      before={at > 0}
      after={at < all.length - 1}
      going={going}
      onGo={setGoing}
      onClose={onClose}
    />
  );
}

// Where the file is among the spots, of which it was the one at last. While a
// turn goes on, a picture may be drawn anew, give way to one just like it, or
// be replaced: it is then where the nearest such one is, or where it was.
function placeOf(file: Shown, all: Spot[], last: number): number {
  const itself = all.findIndex(({ has }) => has === file);
  if (itself >= 0) return itself;
  const [nearest = Math.min(last, all.length - 1)] = all
    .flatMap(({ has }, at) =>
      isRead(has) && has.name === file.name && has.size === file.size ? at : [],
    )
    .sort((one, other) => Math.abs(one - last) - Math.abs(other - last));
  return nearest;
}

// The turn that shows the element, or the response that follows one.
const turnOf = (element: Element) =>
  element.closest("[data-turn]") ?? element.closest("article");

// An item of a list, where the album has the picture that it shows, if it
// does. again tells that it is the same as one before.
export function InAlbum({
  picture,
  again,
  children,
}: {
  picture?: Shown;
  again?: boolean;
  children: ReactNode;
}) {
  const { put } = useAlbum();
  const add = useCallback(
    (element: HTMLLIElement) =>
      picture && put({ element, has: picture, again }),
    [put, picture, again],
  );
  return <li ref={add}>{children}</li>;
}

// Stands where pictures may show once what is there is read, if there is an
// album. That goes on by itself, or read begins it as the person comes there
// from another picture. Its key is another once some of it was read.
export function Unread({ read }: { read?: () => unknown }) {
  const put = useContext(AlbumContext)?.put;
  const latest = useRef(read);
  useLayoutEffect(() => {
    latest.current = read;
  });
  const add = useCallback(
    (element: HTMLSpanElement) =>
      put?.({
        element,
        has: { coming: true, read: () => latest.current?.() },
      }),
    [put],
  );
  return <span ref={add} hidden />;
}
