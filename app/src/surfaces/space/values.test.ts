// @vitest-environment node
import { expect, test } from "vitest";
import type { Check } from "../../client/api.ts";
import { outcome } from "./checks.ts";
import {
  brief,
  filledOf,
  headersFrom,
  headersOf,
  valueOf,
  wrongName,
  wrongWith,
} from "./values.ts";

test("fills a form in with a value as it is kept, and gives a request what the form has", () => {
  expect(filledOf(undefined)).toEqual({ kind: "none", text: "" });
  expect(filledOf({ value: "org-acme" })).toEqual({
    kind: "plain",
    text: "org-acme",
  });
  expect(filledOf({ secret: { stored: true } })).toEqual({
    kind: "stored",
    text: "",
  });
  expect(filledOf({ secret: { key: "openai" } })).toEqual({
    kind: "key",
    text: "openai",
  });
  // An endpoint that takes the senders' tokens has no key.
  expect(filledOf(undefined, "user_token").kind).toBe("sender");

  expect(valueOf({ kind: "none", text: "" })).toBeUndefined();
  expect(valueOf({ kind: "sender", text: "" })).toBeUndefined();
  expect(valueOf({ kind: "plain", text: "a b" })).toEqual({ value: "a b" });
  expect(valueOf({ kind: "secret", text: "sk-1" })).toEqual({
    secret: { value: "sk-1" },
  });
  expect(valueOf({ kind: "stored", text: "" })).toEqual({
    secret: { stored: true },
  });
  expect(valueOf({ kind: "key", text: " openai " })).toEqual({
    secret: { key: "openai" },
  });
});

test("gives a request the headers of a form, their names in lowercase", () => {
  const filled = headersOf([
    { name: "x-team", value: "a" },
    { name: "authorization", secret: { stored: true } },
  ]);
  expect(filled).toEqual([
    { name: "x-team", kind: "plain", text: "a" },
    { name: "authorization", kind: "stored", text: "" },
  ]);
  expect(
    headersFrom([...filled, { name: " X-Key ", kind: "key", text: "gateway" }]),
  ).toEqual([
    { name: "x-team", value: "a" },
    { name: "authorization", secret: { stored: true } },
    { name: "x-key", secret: { key: "gateway" } },
  ]);
});

test("says what a value or the name of a header lacks", () => {
  expect(wrongWith({ kind: "none", text: "" })).toBeUndefined();
  expect(wrongWith({ kind: "stored", text: "" })).toBeUndefined();
  expect(wrongWith({ kind: "plain", text: "" })).toBe("Give a value");
  expect(wrongWith({ kind: "secret", text: "" })).toBe("Give a value");
  expect(wrongWith({ kind: "key", text: " " })).toBe("Give a key");
  expect(wrongWith({ kind: "key", text: "openai" })).toBeUndefined();
  expect(wrongName("")).toBe("Give a name");
  expect(wrongName("x-team.id_1~")).toBeUndefined();
  expect(wrongName("x team")).toMatch(/letters, digits/);
});

test("says in a few words how a key is kept", () => {
  expect(brief(undefined)).toBe("No key");
  expect(brief(undefined, "user_token")).toBe("Sender's token");
  expect(brief({ secret: { key: "openai" } })).toBe("Secret store · openai");
  expect(brief({ secret: { stored: true } })).toBe("Stored secret");
  expect(brief({ value: "sk-plain" })).toBe("Plain text");
});

test("says how a check went, and whether the endpoint is well", () => {
  const says = (check: Check) => outcome(check, "models");
  expect(says({ reached: true, status: 200, models: ["a", "b"] })).toEqual({
    well: true,
    says: "Reached: 2 models",
  });
  expect(says({ reached: true, models: ["a"] }).says).toBe("Reached: 1 model");
  expect(
    says({ reached: false, reason: "the endpoint refused the connection" }),
  ).toEqual({
    well: false,
    says: "Not reached: the endpoint refused the connection",
  });
  expect(says({ reached: false })).toEqual({
    well: false,
    says: "Not reached",
  });
  // An endpoint that answers and lists nothing is not well either.
  expect(
    says({
      reached: true,
      status: 401,
      reason: "the endpoint did not list its models",
      message: "Incorrect API key provided",
    }),
  ).toEqual({
    well: false,
    says: "Reached, but it lists no models: the endpoint did not list its models",
    said: "Incorrect API key provided",
  });
  expect(says({ reached: true, status: 404 }).says).toBe(
    "Reached, but it lists no models: HTTP 404",
  );
  expect(outcome({ reached: true, tools: ["search"] }, "tools").says).toBe(
    "Reached: 1 tool",
  );
});
