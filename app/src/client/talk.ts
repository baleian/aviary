import type { A2A, Told } from "./a2a.ts";
import type { Turn } from "./api.ts";
import { after } from "./turn.ts";

const none: readonly Turn[] = [];

// The turns that this window sent and follows: each as its stream tells
// it, until what the server recorded of it has been read in its place.
export class Talk {
  readonly #a2a: A2A;
  readonly #read: (session: string) => Promise<unknown>;
  readonly #turns = new Map<string, readonly Turn[]>();
  readonly #listeners = new Set<() => void>();

  // read reads again what the server has of a session: it is called when
  // the server has taken a message to the session, and awaited when a turn
  // that was followed is followed no longer.
  constructor(a2a: A2A, read: (session: string) => Promise<unknown>) {
    this.#a2a = a2a;
    this.#read = read;
  }

  // Calls the listener whenever a turn that is followed changes.
  readonly subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => void this.#listeners.delete(listener);
  };

  // The turns of the session that this window follows, in the order in
  // which it sent them.
  turns(session: string): readonly Turn[] {
    return this.#turns.get(session) ?? none;
  }

  // Sends the text to the agent's session, and follows the turn. It
  // resolves once the server has taken the message, and rejects if the
  // server did not take it.
  async send(agent: string, session: string, text: string): Promise<void> {
    // Until the server tells the turn, the message stands for it.
    let id = `sending:${crypto.randomUUID()}`;
    this.#put(session, id, {
      id,
      seq: 0,
      state: "queued",
      created_at: new Date().toISOString(),
      message: { messageId: "", role: "ROLE_USER", parts: [{ text }] },
    });
    const stream = this.#a2a.send(agent, { text, session });
    try {
      const first = await stream.next();
      if (first.done || !("turn" in first.value)) {
        throw new Error("The agent told no turn for the message.");
      }
      this.#put(session, id, first.value.turn);
      id = first.value.turn.id;
    } catch (error) {
      this.#put(session, id, null);
      throw error;
    }
    void this.#read(session).catch(() => {});
    void this.#follow(session, id, stream);
  }

  // Sends the text to the agent as the first message of a new session,
  // and follows the turn. It resolves with the session once the server
  // has opened it, and rejects if the server did not take the message.
  async open(agent: string, text: string): Promise<string> {
    const stream = this.#a2a.send(agent, { text });
    const first = await stream.next();
    if (first.done || !("turn" in first.value)) {
      throw new Error("The agent told no turn for the message.");
    }
    const { turn, session } = first.value;
    this.#put(session, turn.id, turn);
    void this.#read(session).catch(() => {});
    void this.#follow(session, turn.id, stream);
    return session;
  }

  // Has the agent stop the turn of the session. A turn that this window
  // does not follow is read again once it has stopped.
  async stop(agent: string, session: string, turn: string): Promise<void> {
    await this.#a2a.cancel(agent, turn);
    if (!this.turns(session).some((other) => other.id === turn)) {
      await this.#read(session);
    }
  }

  async #follow(session: string, id: string, stream: AsyncGenerator<Told>) {
    try {
      for await (const told of stream) {
        const turn = this.turns(session).find((other) => other.id === id);
        if (!turn) break;
        this.#put(
          session,
          id,
          "turn" in told
            ? told.turn
            : after(turn, told.event, told.at ?? new Date().toISOString()),
        );
      }
    } catch {
      // The stream was lost. What the server has of the turn is read below.
    }
    await this.#read(session).catch(() => {});
    this.#put(session, id, null);
  }

  // Puts the turn in the place of the one with the ID, or adds it, or
  // with null takes that one away.
  #put(session: string, id: string, turn: Turn | null) {
    const turns = this.turns(session);
    const next = turns.some((other) => other.id === id)
      ? turns.flatMap((other) => (other.id === id ? (turn ?? []) : other))
      : turn
        ? [...turns, turn]
        : turns;
    if (next.length === 0) this.#turns.delete(session);
    else this.#turns.set(session, next);
    for (const listener of this.#listeners) listener();
  }
}
