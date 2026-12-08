// An example of an installation, for development without one and for tests.
import type { Me, Space } from "../client/api.ts";

export const me: Me = {
  kind: "person",
  issuer: "https://idp.example.com/realms/company",
  subject: "5d6b1f0e-8c3a-4e7b-9a21-0f4c6d8e2b13",
  name: "Ada Kim",
  admin: false,
  roles: {
    default: "member",
    growth: "member",
    payments: "editor",
    platform: "editor",
    research: "member",
    support: "member",
  },
};

export const spaces: Space[] = Object.entries(me.roles ?? {}).map(
  ([name, role]) => ({ name, created_at: "2026-12-01T09:00:00Z", role }),
);
