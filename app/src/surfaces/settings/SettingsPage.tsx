import { linkOptions, useRouter, useRouterState } from "@tanstack/react-router";
import { X } from "lucide-react";
import type { ReactNode } from "react";
import { among } from "../../shell/among.ts";
import { Page } from "../../shell/Page.tsx";
import { useMe } from "../../shell/queries.ts";
import { Tabs } from "../../shell/Tabs.tsx";
import { IconButton } from "../../ui/IconButton.tsx";

const appearance = {
  name: "Appearance",
  to: linkOptions({ to: "/settings/appearance", ...among }),
};
const account = {
  name: "Account",
  to: linkOptions({ to: "/settings/account", ...among }),
};

// A kind of the settings of the app, beside the others. Where callers do not
// sign in, there is no account. What closes the settings goes back to where
// the person was, if they came from the app, or else to the app's address.
export function SettingsPage({
  name,
  children,
}: {
  name: string;
  children: ReactNode;
}) {
  const me = useMe();
  const router = useRouter();
  const fromApp = useRouterState({
    select: (state) => state.location.state.fromApp,
  });
  return (
    <Page
      label={name}
      title="Settings"
      tools={
        <IconButton
          label="Back to the app"
          glyph={X}
          onClick={() =>
            fromApp ? router.history.back() : router.navigate({ to: "/" })
          }
        />
      }
      tabs={
        <Tabs
          label="Settings"
          tabs={me.kind === "person" ? [appearance, account] : [appearance]}
        />
      }
    >
      {children}
    </Page>
  );
}
