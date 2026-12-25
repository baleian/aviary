import { expect, test } from "vitest";
import type { Me, Session } from "../client/api.ts";
import { actsIn, manages } from "./roles.ts";

test("changing sign-in keeps administrator controls without transferring ownership", () => {
  const owner = { issuer: "issuer", subject: "alice" };
  const signed: Me = { kind: "person", admin: true, ...owner };
  const anonymous: Me = { kind: "anyone", admin: true };
  const shared: Session = {
    id: "1",
    agent_id: "a",
    title: "One",
    created_at: "",
    active_at: "",
  };
  const owned = { ...shared, owner };
  expect(actsIn(signed, owned)).toBe(true);
  expect(actsIn(anonymous, shared)).toBe(true);
  expect(actsIn(anonymous, owned)).toBe(false);
  expect(actsIn(signed, shared)).toBe(false);
  expect(manages(anonymous, owned)).toBe(true);
  expect(manages(signed, shared)).toBe(true);
});
