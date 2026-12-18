import {
  type A2A,
  type Acted,
  messageOf,
  type Sent,
  type Told,
} from "./a2a.ts";
import type { Turn } from "./api.ts";
import { again, wait } from "./events.ts";
import { after, ended } from "./turn.ts";

const none: readonly Turn[] = [];

// How many times in a row the server may fail to say how a turn is before
// the turn is followed no longer.
const tries = 6;

// The turns that this window follows: those that it sent, and those that
// go on in a session that it shows. Each is as its stream tells it, until
// what the server recorded of it has been read in its place.
export class Talk {
  readonly #a2a: A2A;
  readonly #read: (session: string) => Promise<unknown>;
  readonly #titled?: (session: string, title: string) => void;
  readonly #turns = new Map<string, readonly Turn[]>();
  readonly #listeners = new Set<() => void>();
  // The messages on their way to each session, until the server has told
  // their turns, and the turns that are followed.
  readonly #sending = new Map<string, Set<Promise<unknown>>>();
  readonly #followed = new Map<string, symbol>();

  // read reads again what the server has of a session: it is called when
  // the server has taken a message to the session, and awaited when a turn
  // that was followed is followed no longer. titled is called with the
  // title that the harness of a turn that is followed gives the
  // conversation, which the server leaves to its clients to give the
  // session.
  constructor(
    a2a: A2A,
    read: (session: string) => Promise<unknown>,
    titled?: (session: string, title: string) => void,
  ) {
    this.#a2a = a2a;
    this.#read = read;
    this.#titled = titled;
  }

  // Calls the listener whenever a turn that is followed changes.
  readonly subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => void this.#listeners.delete(listener);
  };

  // The turns of the session that this window follows, in the order in
  // which it began to.
  turns(session: string): readonly Turn[] {
    return this.#turns.get(session) ?? none;
  }

  // Read one request directly, even if newer messages fill the latest page.
  async request(agent: string, id: string, signal: AbortSignal) {
    const turn = await this.#a2a.turn(agent, id, signal);
    return turn?.waiting ? turn : null;
  }

  // Sends the message to the agent's session, and follows the turn. It
  // resolves once the server has taken the message, and rejects if the
  // server did not take it.
  async send(agent: string, session: string, message: Sent): Promise<void> {
    // Until the server tells the turn, the message stands for it.
    const sent = `sending:${crypto.randomUUID()}`;
    this.#put(session, sent, {
      id: sent,
      seq: 0,
      state: "queued",
      created_at: new Date().toISOString(),
      message: { messageId: "", ...messageOf(message) },
    });
    const stream = this.#a2a.send(agent, { ...message, session });
    const taken = (async () => {
      const first = await stream.next();
      if (first.done || !("turn" in first.value)) {
        throw new Error("The agent told no turn for the message.");
      }
      this.#put(session, sent, first.value.turn);
      this.#followed.set(first.value.turn.id, Symbol());
      return first.value.turn.id;
    })();
    const sending = this.#sending.get(session) ?? new Set();
    this.#sending.set(session, sending.add(taken));
    try {
      const id = await taken;
      void this.#read(session).catch(() => {});
      void this.#watch(agent, session, id, stream);
    } catch (error) {
      this.#put(session, sent, null);
      throw error;
    } finally {
      sending.delete(taken);
    }
  }

  // Sends the message to the agent as the first of a new session, and
  // follows the turn. It resolves with the session once the server has
  // opened it, and rejects if the server did not take the message.
  async open(agent: string, message: Sent): Promise<string> {
    const stream = this.#a2a.send(agent, message);
    const first = await stream.next();
    if (first.done || !("turn" in first.value)) {
      throw new Error("The agent told no turn for the message.");
    }
    const { turn, session } = first.value;
    this.#put(session, turn.id, turn);
    void this.#read(session).catch(() => {});
    void this.#watch(agent, session, turn.id, stream);
    return session;
  }

  // Follows a turn of the session that goes on, which another client sent
  // or whose stream this window has no longer. It does nothing for a turn
  // that is followed already.
  async follow(agent: string, session: string, turn: string): Promise<void> {
    // The turn may be that of a message that is on its way.
    await Promise.allSettled(this.#sending.get(session) ?? []);
    if (this.#followed.has(turn)) return;
    await this.#watch(agent, session, turn);
  }

  // Answers the request of a turn that waits for a person with one of its
  // options, and follows the turn as it goes on. It resolves once the
  // server has taken the answer, and rejects if it did not take it.
  async answer(
    agent: string,
    session: string,
    turn: string,
    request: string,
    option: string,
  ): Promise<void> {
    const stream = this.#a2a.answer(agent, { session, turn, request, option });
    const first = await stream.next();
    if (first.done || !("turn" in first.value)) {
      throw new Error("The agent told no turn for the answer.");
    }
    // A turn that waits has no stream, so none follows it but this one.
    this.#put(session, turn, first.value.turn);
    void this.#watch(agent, session, turn, stream);
  }

  // Answers on the surface on which the agent of the turn waits, with what
  // the person wrote or the button that they pressed, and the surface's
  // data if they changed it. It resolves once the server has taken the
  // answer, and rejects if it did not.
  async reply(
    agent: string,
    session: string,
    turn: string,
    answer: {
      surface: string;
      text: string;
      action?: Acted["action"];
      data?: Record<string, unknown>;
    },
  ): Promise<void> {
    const stream = this.#a2a.reply(agent, { session, turn, ...answer });
    const first = await stream.next();
    if (first.done || !("turn" in first.value)) {
      throw new Error("The agent told no turn for the answer.");
    }
    // A turn that waits has no stream, so none follows it but this one.
    this.#put(session, turn, first.value.turn);
    void this.#watch(agent, session, turn, stream);
  }

  // Has the agent stop the turn of the session. A turn that this window
  // does not follow is read again once it has stopped.
  async stop(agent: string, session: string, turn: string): Promise<void> {
    await this.#a2a.cancel(agent, turn);
    if (!this.#followed.has(turn)) await this.#read(session);
  }

  // Follows the turn until it has ended or waits for a person: by the
  // stream, if one tells it already, and then by a stream of its own
  // whenever one is over while the turn goes on. What the server has of
  // the session is read then, and the turn is followed no longer.
  async #watch(
    agent: string,
    session: string,
    id: string,
    stream?: AsyncGenerator<Told>,
  ) {
    // Answering can start a new stream while the old one is reading back
    // the session. Only the current stream may replace or drop its turn.
    const token = Symbol();
    this.#followed.set(id, token);
    const current = () => this.#followed.get(id) === token;
    for (let failed = 0; failed < tries && current();) {
      let lost = false;
      try {
        for await (const told of stream ?? this.#a2a.follow(agent, id)) {
          if (!current()) return;
          const turn = this.#turn(session, id);
          if ("turn" in told) this.#put(session, id, told.turn);
          else if (told.event.type === "session.update") {
            const { title } = told.event.data;
            if (typeof title === "string" && title) {
              this.#titled?.(session, title);
            }
          } else if (turn) {
            const at = told.at ?? new Date().toISOString();
            this.#put(session, id, after(turn, told.event, at));
          }
        }
      } catch {
        lost = true;
      }
      if (!current()) return;
      stream = undefined;
      if (!lost && this.#over(session, id)) break;
      // The stream is over, and not the turn, for all that it told: the
      // server is asked how the turn is, and for another stream in a while.
      const turn = await this.#a2a.turn(agent, id).catch(() => undefined);
      if (!current()) return;
      if (turn) {
        this.#put(session, id, turn);
        if (this.#over(session, id)) break;
      }
      failed = turn ? 0 : failed + 1;
      await wait(again.ms * Math.min(2 ** failed, 30));
    }
    if (!current()) return;
    const refreshed = await this.#read(session).then(
      () => true,
      () => false,
    );
    if (!current()) return;
    this.#followed.delete(id);
    const last = this.#turn(session, id);
    if (refreshed || !last || !ended(last)) this.#put(session, id, null);
  }

  #turn(session: string, id: string): Turn | undefined {
    return this.turns(session).find((other) => other.id === id);
  }

  // Whether the turn, as it was told, has ended or waits for a person.
  #over(session: string, id: string): boolean {
    const turn = this.#turn(session, id);
    return turn !== undefined && (ended(turn) || turn.waiting === true);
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
