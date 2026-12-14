import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { MessageSquarePlus, Pencil, X } from "lucide-react";
import type { ReactNode } from "react";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { editsIn } from "../../shell/roles.ts";
import { CopyButton } from "../../ui/CopyButton.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { Mark } from "../../ui/Mark.tsx";
import sheet from "../../ui/sheet.module.css";
import { amount, dayAndTime } from "../../ui/when.ts";
import { providersQuery } from "../space/queries.ts";
import registry from "../space/Registry.module.css";
import styles from "./AgentView.module.css";
import { agentQuery } from "./queries.ts";

// An agent of a space: what it is, what runs it, and how to call it over
// A2A from outside the app. Its provider and its MCP servers lead to what
// the space has registered of them. From here a chat with it begins, and
// the space's editors change it.
export function AgentView() {
  const { space, agent: id } = useParams({
    from: "/window/s/$space/agents/$agent",
  });
  const api = useApi();
  const me = useMe();
  const found = useSpace();
  const navigate = useNavigate();
  const agent = useSuspenseQuery(agentQuery(api, id)).data.value;
  // The provider's name, once the space's are read.
  const provider = useQuery(providersQuery(api, space)).data?.find(
    (other) => other.id === agent.provider,
  );
  const address = api.agentAddress(agent.id);
  const signedIn = me.kind === "person";
  const open = agent.open_sessions ?? 0;
  return (
    <section
      className={`${sheet.sheet} ${registry.one}`}
      aria-label={agent.name}
    >
      <header className={registry.head}>
        <Mark small name={agent.name} />
        <h2>{agent.name}</h2>
        <span className={registry.tools}>
          <Link
            to="/s/$space/chat/new"
            params={{ space }}
            state={{ agent: agent.id }}
            className={registry.new}
          >
            <Icon glyph={MessageSquarePlus} />
            New chat
          </Link>
          {found && editsIn(me, found) && (
            <IconButton
              label="Change"
              glyph={Pencil}
              onClick={() =>
                void navigate({
                  to: "/s/$space/agents/$agent/edit",
                  params: { space, agent: agent.id },
                })
              }
            />
          )}
          <IconButton
            label="Close"
            glyph={X}
            onClick={() =>
              void navigate({ to: "/s/$space/agents", params: { space } })
            }
          />
        </span>
      </header>
      <div className={registry.fields}>
        {agent.description && (
          <p className={styles.does}>{agent.description}</p>
        )}
        <dl className={styles.facts}>
          <dt>Harness</dt>
          <dd>{agent.harness}</dd>
          <dt>Model</dt>
          <dd>
            {agent.model}
            {provider && (
              <>
                {" · "}
                <Link
                  to="/s/$space/manage/providers/$provider"
                  params={{ space, provider: provider.id }}
                >
                  {provider.name}
                </Link>
              </>
            )}
          </dd>
          <dt>MCP servers</dt>
          <dd>
            {agent.mcp_servers?.length
              ? agent.mcp_servers.map((server, nth) => (
                  <span key={server}>
                    {nth > 0 && ", "}
                    <Link
                      to="/s/$space/manage/mcp-servers/$server"
                      params={{ space, server }}
                    >
                      {agent.mcp_server_names?.[nth] ?? server}
                    </Link>
                  </span>
                ))
              : "None"}
          </dd>
          <dt>A2UI</dt>
          <dd>{agent.a2ui ? "On" : "Off"}</dd>
          <dt>Sessions</dt>
          <dd>{open === 0 ? "None open" : `${open} open`}</dd>
          {agent.usage?.total_tokens !== undefined && (
            <>
              <dt>Tokens</dt>
              <dd>{amount(agent.usage.total_tokens)}</dd>
            </>
          )}
          <dt>Changed</dt>
          <dd>{dayAndTime(agent.updated_at)}</dd>
        </dl>
        {agent.instructions && (
          <Part name="Instructions">
            <pre className={styles.instructions}>{agent.instructions}</pre>
          </Part>
        )}
        <Part name="A2A address" copies={address}>
          <pre className={styles.code}>{address}</pre>
        </Part>
        <Part
          name="curl"
          copies={curl(address, signedIn)}
          note={signedIn ? "TOKEN is your sign-in token" : undefined}
        >
          <pre className={styles.code}>{curl(address, signedIn)}</pre>
        </Part>
        <Part
          name="Python"
          copies={python(address, signedIn)}
          note="pip install a2a-sdk httpx"
        >
          <pre className={styles.code}>{python(address, signedIn)}</pre>
        </Part>
      </div>
    </section>
  );
}

// A part of what there is to know of an agent, under its name. What it
// copies is copied by the button at the end of its name.
function Part({
  name,
  note,
  copies,
  children,
}: {
  name: string;
  note?: string;
  copies?: string;
  children: ReactNode;
}) {
  return (
    <section className={styles.part} aria-label={name}>
      <header>
        <h3>{name}</h3>
        {note && <span>{note}</span>}
        {copies !== undefined && <CopyButton text={copies} what={name} />}
      </header>
      {children}
    </section>
  );
}

// The command that sends the agent a message.
function curl(address: string, signedIn: boolean): string {
  return [
    `curl -X POST ${address}/message:send \\`,
    "  -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' \\",
    ...(signedIn ? ['  -H "Authorization: Bearer $TOKEN" \\'] : []),
    `  -d '{"message": {"messageId": "1", "role": "ROLE_USER", "parts": [{"text": "Hello"}]}}'`,
  ].join("\n");
}

// A program that sends the agent a message with the A2A SDK.
function python(address: string, signedIn: boolean): string {
  const client = signedIn
    ? 'httpx.AsyncClient(timeout=None, headers={"Authorization": f"Bearer {TOKEN}"})'
    : "httpx.AsyncClient(timeout=None)";
  return [
    "import asyncio, httpx",
    "from a2a.client import ClientConfig, create_client",
    "from a2a.helpers import get_stream_response_text, new_text_message",
    "from a2a.types import Role, SendMessageRequest",
    "",
    "async def main():",
    `    config = ClientConfig(httpx_client=${client})`,
    `    async with await create_client("${address}", config) as agent:`,
    '        message = new_text_message("Hello", role=Role.ROLE_USER)',
    "        async for event in agent.send_message(SendMessageRequest(message=message)):",
    '            print(get_stream_response_text(event), end="", flush=True)',
    "",
    "asyncio.run(main())",
  ].join("\n");
}
