import { Link } from "@tanstack/react-router";
import { Group, Page, Row } from "../../shell/Page.tsx";
import { useMe, useSpace } from "../../shell/queries.ts";
import { roleName } from "../../shell/roles.ts";
import styles from "./Overview.module.css";

const day = new Intl.DateTimeFormat("en-US", {
  year: "numeric",
  month: "short",
  day: "numeric",
});

// What a space is: the caller's role in it, and the secret store that it
// declares, which has a page of its own.
export function Overview() {
  // The route found the space.
  const space = useSpace()!;
  const me = useMe();
  const role = me.admin
    ? "Administrator"
    : space.role
      ? roleName(space.role)
      : undefined;
  const vault = space.secret_provider?.vault;
  return (
    <Page title="Space settings">
      <Group label="General">
        <Row name="Name">{space.name}</Row>
        {role && <Row name="Your role">{role}</Row>}
        <Row name="Created">{day.format(new Date(space.created_at))}</Row>
        <Row name="Secret store">
          {vault ? (
            <Link
              to="/s/$space/manage/secret-store"
              params={{ space: space.name }}
              className={styles.link}
            >
              {vault.path}
            </Link>
          ) : (
            "None"
          )}
        </Row>
      </Group>
    </Page>
  );
}
