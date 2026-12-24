import { useQuery } from "@tanstack/react-query";
import { linkOptions } from "@tanstack/react-router";
import { useApi, useSpace } from "../../shell/queries.ts";
import { Tabs } from "../../shell/Tabs.tsx";
import { providersQuery, serversQuery } from "./queries.ts";

// What the agents of the space connect to, each kind on a page of its own:
// the models that they think with, the tools that they use, and where the
// keys of both are kept, if the space declares a secret store.
export function ConnectionTabs() {
  // The route found the space.
  const space = useSpace()!;
  const api = useApi();
  const providers = useQuery(providersQuery(api, space.name)).data;
  const servers = useQuery(serversQuery(api, space.name)).data;
  const params = { space: space.name };
  return (
    <Tabs
      label="Connections"
      tabs={[
        {
          name: "Model providers",
          to: linkOptions({ to: "/s/$space/manage/providers", params }),
          count: providers?.length,
        },
        {
          name: "MCP servers",
          to: linkOptions({ to: "/s/$space/manage/mcp-servers", params }),
          count: servers?.length,
        },
        ...(space.secret_provider
          ? [
              {
                name: "Secret store",
                to: linkOptions({
                  to: "/s/$space/manage/secret-store",
                  params,
                }),
              },
            ]
          : []),
      ]}
    />
  );
}
