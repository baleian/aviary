import { type KeyboardEvent, useLayoutEffect, useRef, useState } from "react";
import { Use } from "../../ui/Icon.tsx";

// Say is where a person answers in words on a surface that waits for them,
// as when they ask for a change to a draft. onSay reports whether the words
// were taken, and the box is emptied if they were.
export function Say({
  to,
  onSay,
}: {
  // Whom the words go to, as the agent is named.
  to: string;
  onSay: (text: string) => Promise<boolean>;
}) {
  const box = useRef<HTMLTextAreaElement | null>(null);
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);

  // The box is as tall as what is written in it, up to its limit.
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
    // Enter sends, except while an input method composes a character.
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
        // What is on its way is not written on.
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
