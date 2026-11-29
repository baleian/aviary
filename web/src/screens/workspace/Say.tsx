import { type KeyboardEvent, useLayoutEffect, useRef, useState } from "react";
import { Use } from "../../ui/Icon.tsx";

// Say is the box for answering a waiting surface in words, for example to ask
// for a change to a draft. onSay reports whether the text was accepted; if it
// was, the box is cleared.
export function Say({
  to,
  onSay,
}: {
  // The agent's name.
  to: string;
  onSay: (text: string) => Promise<boolean>;
}) {
  const box = useRef<HTMLTextAreaElement | null>(null);
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);

  // Grow with the text, up to a limit.
  useLayoutEffect(() => {
    const node = box.current;
    if (!node) return;
    node.style.height = "auto";
    node.style.height = Math.min(node.scrollHeight, 144) + "px";
  }, [text]);

  const blocked = !text.trim() || sending;
  async function send() {
    if (blocked) return;
    setSending(true);
    try {
      if (await onSay(text.trim())) setText("");
    } finally {
      setSending(false);
    }
  }
  function keyed(event: KeyboardEvent<HTMLTextAreaElement>) {
    // Enter sends, except while an input method is composing.
    const composing = event.nativeEvent.isComposing || event.keyCode === 229;
    if (event.key !== "Enter" || event.shiftKey || composing) return;
    event.preventDefault();
    void send();
  }

  return (
    <div className="a2-say">
      <textarea
        ref={box}
        rows={1}
        aria-label="Answer"
        placeholder={`Reply to ${to}…`}
        value={text}
        // Edits made while sending would be lost when the box is cleared.
        readOnly={sending}
        onChange={(event) => setText(event.target.value)}
        onKeyDown={keyed}
      />
      <button
        className="send"
        type="button"
        title="Send"
        aria-label="Send answer"
        disabled={blocked}
        onClick={() => void send()}
      >
        {sending ? (
          <span className="ring" />
        ) : (
          <Use symbol="wing" className="i f" viewBox="0 0 36 18" />
        )}
      </button>
    </div>
  );
}
