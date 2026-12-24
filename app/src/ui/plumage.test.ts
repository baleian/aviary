import { expect, test } from "vitest";
import { type Plumage, plumages } from "./plumage.ts";

const agents = (count: number) =>
  Array.from({ length: count }, (_, nth) => ({
    name: `agent-${nth}`,
    created_at: new Date(Date.UTC(2026, 0, 1, 0, nth)).toISOString(),
  }));

// What tells one bird from another.
const look = ({ species, turned }: Plumage) =>
  `${species.tones.join()} ${turned}`;

test("gives no two agents of a space the same bird, however many it has", () => {
  for (const count of [2, 10, 24, 60]) {
    const worn = plumages(agents(count));
    expect(worn.size).toBe(count);
    expect(new Set([...worn.values()].map(look)).size).toBe(count);
  }
  // The birds are as they are while there is one for each.
  expect(
    [...plumages(agents(24)).values()].every(({ turned }) => turned === 0),
  ).toBe(true);
});

test("leaves an agent its bird as others come, in whatever order they are listed", () => {
  const before = plumages(agents(12));
  const after = plumages(agents(40).toReversed());
  for (const [name, plumage] of before)
    expect(look(after.get(name)!)).toBe(look(plumage));
});
