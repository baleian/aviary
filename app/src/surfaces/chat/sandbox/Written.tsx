import {
  type Ref,
  useImperativeHandle,
  useEffect,
  useEffectEvent,
  useRef,
  useState,
} from "react";
import { said } from "../../../ui/said.ts";
import type { Editor } from "./editor.ts";
import styles from "./FilePanel.module.css";

// The text of the open file in an editor, which is read when the first
// file needs it. The editor has the file's text, and follows it as the
// file is read again, until the person writes in it: then it has what
// they wrote, also after it was put away and shown again.
export function Written({
  ref,
  wrap,
  name,
  text,
  written,
  unsaved,
  locked,
  onWrite,
  onSave,
}: {
  ref: Ref<{ find: () => void }>;
  wrap: boolean;
  name: string;
  text: string;
  // What the person wrote in the file and did not save, if anything.
  written: () => string | undefined;
  unsaved: boolean;
  locked: boolean;
  onWrite: (text: string) => void;
  onSave: () => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  const editor = useRef<Editor>(null);
  useImperativeHandle(ref, () => ({ find: () => editor.current?.find() }), []);
  const [position, setPosition] = useState({ line: 1, column: 1, lines: 1 });
  const [language, setLanguage] = useState<string>();
  const made = language !== undefined;
  const [broken, setBroken] = useState<string>();
  const wrote = useEffectEvent(onWrite);
  const saved = useEffectEvent(onSave);
  const first = useEffectEvent(() => ({ text: written() ?? text, locked }));
  useEffect(() => {
    let gone = false;
    import("./editor.ts").then(
      ({ Editor }) => {
        if (gone) return;
        const { text, locked } = first();
        editor.current = new Editor(host.current!, name, text, locked, {
          changed: (written) => wrote(written),
          saved: () => saved(),
          position: setPosition,
        });
        setLanguage(editor.current.language);
      },
      (error: unknown) => gone || setBroken(said(error)),
    );
    return () => {
      gone = true;
      editor.current?.dispose();
      editor.current = null;
    };
  }, [name]);
  useEffect(() => {
    if (made && !unsaved) editor.current?.put(text);
  }, [made, unsaved, text]);
  useEffect(() => {
    if (made) editor.current?.lock(locked);
  }, [made, locked]);
  useEffect(() => {
    if (made) editor.current?.wrap(wrap);
  }, [made, wrap]);
  if (broken) {
    return (
      <p className={styles.none} role="alert">
        Not shown: {broken}
      </p>
    );
  }
  return (
    <>
      <div ref={host} className={styles.text} />
      {made && (
        <div className={styles.status}>
          <span>
            {position.lines.toLocaleString("en-US")}{" "}
            {position.lines === 1 ? "line" : "lines"}
          </span>
          <span>
            Ln {position.line}, Col {position.column}
          </span>
          <span>{language}</span>
        </div>
      )}
    </>
  );
}
