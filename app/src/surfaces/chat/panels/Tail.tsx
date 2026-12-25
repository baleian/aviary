import { ArrowDown } from "lucide-react";
import {
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { Icon } from "../../../ui/Icon.tsx";
import { Earlier } from "../Earlier.tsx";
import { Pictured } from "../files/Pictured.tsx";
import styles from "./Background.module.css";

// A record that is read at its end and stays there as it grows, until the
// person goes up. first tells where what it shows begins, and onEarlier
// reads what is before that, which leaves what they were reading in place.
export function Tail({
  first,
  onEarlier,
  children,
}: {
  first?: number;
  onEarlier?: () => Promise<void>;
  children: ReactNode;
}) {
  const area = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true);
  const fromEnd = useRef<number>(undefined);
  const [away, setAway] = useState(false);
  const track = () => {
    const scrolled = area.current;
    if (!scrolled) return;
    atEnd.current =
      scrolled.scrollHeight - scrolled.scrollTop - scrolled.clientHeight < 40;
    setAway(!atEnd.current);
  };
  useEffect(() => {
    const scrolled = area.current!;
    const sized = new ResizeObserver(() => {
      if (atEnd.current) scrolled.scrollTop = scrolled.scrollHeight;
    });
    sized.observe(scrolled);
    sized.observe(scrolled.firstElementChild!);
    return () => sized.disconnect();
  }, []);
  useLayoutEffect(() => {
    if (fromEnd.current === undefined) return;
    const scrolled = area.current!;
    scrolled.scrollTop = scrolled.scrollHeight - fromEnd.current;
    fromEnd.current = undefined;
  }, [first]);
  const earlier = async () => {
    const scrolled = area.current!;
    fromEnd.current = scrolled.scrollHeight - scrolled.scrollTop;
    try {
      await onEarlier!();
    } catch (error) {
      fromEnd.current = undefined;
      throw error;
    }
  };
  return (
    <div className={styles.tail}>
      <div
        ref={area}
        className={styles.record}
        tabIndex={-1}
        onScroll={track}
        onClickCapture={({ target }) => {
          // What the person opens is read from where it begins.
          if (!(target instanceof Element) || !target.closest("summary"))
            return;
          atEnd.current = false;
          requestAnimationFrame(track);
        }}
      >
        <Pictured>
          {onEarlier && <Earlier what="steps" from={first} onRead={earlier} />}
          {children}
        </Pictured>
      </div>
      {away && (
        <button
          type="button"
          className={styles.latest}
          onClick={() => {
            const scrolled = area.current!;
            scrolled.scrollTop = scrolled.scrollHeight;
            scrolled.focus({ preventScroll: true });
          }}
        >
          <Icon glyph={ArrowDown} size={14} /> Back to latest
        </button>
      )}
    </div>
  );
}
