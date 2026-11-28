// The A2UI agent SDK, as the runner calls it in QuickJS, on a global. It
// checks what an agent draws in a turn against the catalogs and the surfaces
// that the turn has drawn, and keeps what is right.
import {
  A2uiRequestProcessor,
  Catalog,
  DirectJsonFormatFactory,
} from "@a2ui/agent";
import structuredClone from "@ungap/structured-clone";

// The SDK clones values with structuredClone of the web platform, which
// QuickJS does not have.
globalThis.structuredClone ??= (value) =>
  structuredClone(value, { lossy: true });

// The messages that a call may draw with. The console takes no other
// messages of an agent, such as a call of a function of the renderer.
const DRAWING = [
  "createSurface",
  "updateComponents",
  "updateDataModel",
  "deleteSurface",
];

let processor;
// What each turn has drawn: its surfaces, as the renderer holds them, and
// how much of its limits it has used.
const turns = new Map();

// bytes returns the length of a text in UTF-8.
function bytes(text) {
  let length = 0;
  for (const character of text) {
    const point = character.codePointAt(0);
    length += point < 0x80 ? 1 : point < 0x800 ? 2 : point < 0x10000 ? 3 : 4;
  }
  return length;
}

globalThis.a2ui = {
  // load takes the documents of the catalogs, as JSON.
  load(catalogs) {
    const loaded = JSON.parse(catalogs).map((document) =>
      Catalog.fromJson(document),
    );
    processor = new A2uiRequestProcessor(
      loaded,
      undefined,
      new DirectJsonFormatFactory(),
    );
  },

  // draw takes what a call of the agent draws in the turn, as text, if all
  // of it is right, and returns its messages as JSON. Otherwise it takes
  // none of it and throws what is wrong. The rules, as JSON, are the bytes
  // that a message and the messages of a turn may have, how many surfaces a
  // turn may create, and the surface that the call waits on, if any.
  draw(turn, text, rules) {
    const { message: largest, turn: most, surfaces, waits } = JSON.parse(rules);
    let drawn = turns.get(turn);
    if (!drawn) {
      drawn = { state: processor.createState(), bytes: 0, created: 0 };
      turns.set(turn, drawn);
    }
    const kept = drawn.state.transaction((state) => {
      const parts = processor.parseResponse(text, { state, wrapped: false });
      const messages = parts.flatMap((part) =>
        part.type === "a2ui" ? part.a2ui : [],
      );
      let total = drawn.bytes;
      let created = drawn.created;
      messages.forEach((message, at) => {
        const kind = DRAWING.find((name) => name in message);
        if (!kind) {
          throw new Error(
            `messages[${at}]: a call draws with ${DRAWING.join(", ")}`,
          );
        }
        const size = bytes(JSON.stringify(message));
        if (size > largest) {
          throw new Error(
            `messages[${at}]: the message has ${size} bytes, and a message may have ${largest}`,
          );
        }
        total += size;
        if (kind === "createSurface") created += 1;
      });
      if (total > most)
        throw new Error(`the messages of a turn may have ${most} bytes in all`);
      if (created > surfaces)
        throw new Error(`a turn may create ${surfaces} surfaces`);
      if (waits != null && !state.surfaceIds.includes(waits)) {
        throw new Error(
          `waits: this turn has no surface ${JSON.stringify(waits)}`,
        );
      }
      return { messages, total, created };
    });
    drawn.bytes = kept.total;
    drawn.created = kept.created;
    return JSON.stringify(kept.messages);
  },

  // end forgets what the turn has drawn.
  end(turn) {
    turns.delete(turn);
  },
};
