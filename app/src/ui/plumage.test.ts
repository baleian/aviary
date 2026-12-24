import { expect, test } from "vitest";
import {
  type Plumage,
  plumageFor,
  plumageOf,
  plumages,
  species,
} from "./plumage.ts";

interface Known {
  name: string;
  created_at: string;
  look?: string;
}

const agents = (count: number): Known[] =>
  Array.from({ length: count }, (_, nth) => ({
    name: `agent-${nth}`,
    created_at: new Date(Date.UTC(2026, 0, 1, 0, nth)).toISOString(),
  }));

const looks = (worn: Map<string, Plumage>) =>
  new Map([...worn].map(([name, { look }]) => [name, look]));

test("gives no two agents of a space the same bird, however many it has", () => {
  for (const count of [2, 10, 24, 60]) {
    const worn = looks(plumages(agents(count)));
    expect(worn.size).toBe(count);
    expect(new Set(worn.values()).size).toBe(count);
  }
  // The birds are as they are while there is one for each.
  expect(
    [...plumages(agents(24)).values()].every(({ turned }) => turned === 0),
  ).toBe(true);
});

test("leaves an agent its bird as others come, in whatever order they are listed", () => {
  const before = looks(plumages(agents(12)));
  const after = looks(plumages(agents(40).toReversed()));
  for (const [name, look] of before) expect(after.get(name)).toBe(look);
});

test("draws an agent as what was picked for it, and the others as before", () => {
  const all = agents(30);
  const before = looks(plumages(all));
  // It is picked for one of the first, on which those after it depended.
  const [first, , third] = all;
  first!.look = before.get("agent-20")!;
  third!.look = "robin/3";
  const after = looks(plumages(all));
  expect(after.get("agent-0")).toBe(before.get("agent-20"));
  expect(after.get("agent-2")).toBe("robin/3");
  before.delete("agent-0");
  before.delete("agent-2");
  for (const [name, look] of before) expect(after.get(name)).toBe(look);
  // Another name leaves it what it is.
  third!.name = "renamed";
  expect(plumages(all).get("renamed")!.look).toBe("robin/3");
});

test("takes the name's own bird for a look that it does not know", () => {
  const [one] = agents(1);
  const own = plumages([one!]).get(one!.name);
  for (const look of ["", "ostrich", "robin/x", "Robin", "constructor"]) {
    expect(plumageOf(look)).toBeUndefined();
    expect(plumages([{ ...one!, look }]).get(one!.name)).toEqual(own);
  }
  expect(plumageOf("robin/2")).toMatchObject({ bird: "robin", turned: 2 });
});

test("finds a new agent a bird that no other is, in other colors once all are taken", () => {
  const taken = new Set(species.filter((bird) => bird !== "wren").slice(1));
  expect(plumageFor("anyone", taken).look).toBe(species[0]);
  const next = plumageFor("anyone", new Set(species));
  expect(next.turned).toBe(1);
  expect(next.bird).toBe(plumageFor("anyone", new Set()).bird);
});
