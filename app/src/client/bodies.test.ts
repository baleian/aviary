// @vitest-environment node
import { expect, test } from "vitest";
import contract from "../../../test/turn-control/examples.json?raw";
import type { Body } from "./api.ts";
import { fieldOf, spliced } from "./bodies.ts";

interface Told {
  name: string;
  data: Record<string, unknown> & { bodies?: Body[] };
}

// The tests of the runner and of the Supervisor read the same examples.
test("the values of the contract are whole with their bodies", () => {
  const examples = JSON.parse(contract) as {
    bodies: { events: Told[]; whole: object[] };
  };
  const { events, whole } = examples.bodies;
  const bodies = new Map<string, string>();
  const read = ({ body, end }: Body) => {
    const bytes = new TextEncoder().encode(bodies.get(body));
    return new TextDecoder().decode(bytes.slice(0, end));
  };
  const told = events.flatMap(({ name, data: { bodies: refs, ...data } }) => {
    if (name === "body") {
      const id = String(data.body);
      bodies.set(id, (bodies.get(id) ?? "") + String(data.text));
      return [];
    }
    for (const field of new Set(refs?.map(fieldOf))) {
      const its = refs!.filter((ref) => fieldOf(ref) === field);
      data[field] = spliced(data[field], its, its.map(read));
    }
    return [data];
  });
  expect(told).toEqual(whole);
});
