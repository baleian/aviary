import {
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { useId, useState } from "react";
import type { Agent, AgentDraft, Versioned } from "../../client/api.ts";
import { Notice } from "../../shell/Notice.tsx";
import { useApi, useSpace } from "../../shell/queries.ts";
import { Field, TextArea, TextInput } from "../../ui/Field.tsx";
import { byName, few, finds } from "../../ui/lists.ts";
import {
  called,
  type Plumage,
  plumageFor,
  plumageOf,
  plumages,
} from "../../ui/plumage.ts";
import { Select } from "../../ui/Select.tsx";
import { useSettled } from "../../ui/settled.ts";
import { Switch } from "../../ui/Switch.tsx";
import { providerCheckQuery } from "../space/checks.ts";
import { Form } from "../space/Form.tsx";
import { providersQuery, serversQuery } from "../space/queries.ts";
import { AgentCard } from "./AgentCard.tsx";
import styles from "./AgentForm.module.css";
import { BirdPicker } from "./BirdPicker.tsx";
import { Examples } from "./Examples.tsx";
import { agentQuery, agentsQuery, harnessesQuery } from "./queries.ts";

// An agent that is not registered yet, for an editor to fill in.
export function NewAgent() {
  return <AgentForm key="new" />;
}

// The agent of the address, for an editor to change, as it was read when
// the form opened.
export function EditAgent() {
  const { agent } = useParams({
    from: "/window/s/$space/agents/$agent/edit",
  });
  const read = useSuspenseQuery(agentQuery(useApi(), agent)).data;
  return <AgentForm key={`${agent}:${read.version}`} read={read} />;
}

// The form of an agent: what it is called and does, which bird it is, what
// runs it, the model that it uses, the MCP servers that it has, whether it
// draws surfaces, what it is told before every turn, and what to ask of it
// for example. An agent's model is one of a provider of its space, and its
// harness does not change. Beside the form is the agent's card, as the space
// will have it.
function AgentForm({ read }: { read?: Versioned<Agent> }) {
  // The route found the space.
  const space = useSpace()!;
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const was = read?.value;
  const providers = useSuspenseQuery(providersQuery(api, space.name)).data;
  const servers = useSuspenseQuery(serversQuery(api, space.name)).data;
  const harnesses = useSuspenseQuery(harnessesQuery(api)).data;
  const agents = useSuspenseQuery(agentsQuery(api, space.name)).data;

  const [name, setName] = useState(was?.name ?? "");
  const [description, setDescription] = useState(was?.description ?? "");
  const [harness, setHarness] = useState(was?.harness ?? harnesses[0] ?? "");
  const [provider, setProvider] = useState(
    was?.provider ?? providers[0]?.id ?? "",
  );
  const [model, setModel] = useState(was?.model ?? "");
  const [used, setUsed] = useState(was?.mcp_servers ?? []);
  const [a2ui, setA2ui] = useState(was?.a2ui ?? false);
  const [instructions, setInstructions] = useState(was?.instructions ?? "");
  const [examples, setExamples] = useState(was?.examples ?? []);
  // What the agent was as the form opened, and what each of the others is.
  const [{ own, worn }] = useState(() => {
    const birds = plumages(agents);
    const others = agents.filter(({ id }) => id !== was?.id);
    return {
      own: was && (plumageOf(was.look) ?? birds.get(was.name)),
      worn: new Map(others.map(({ name }) => [birds.get(name)!.look, name])),
    };
  });
  const [picked, pick] = useState<string>();
  // Until one is picked, the name of a new agent gives it its bird.
  const birdOf = (name: string) =>
    plumageOf(picked) ??
    own ??
    (name ? plumageFor(name, new Set(worn.keys())) : undefined);
  const settled = useSettled(name.trim(), 280);
  const bird = birdOf(settled);
  const [sought, setSought] = useState("");
  // The models that the provider lists are offered for the agent's.
  const chosen = providers.find((other) => other.id === provider);
  const check = useQuery({
    ...(chosen
      ? providerCheckQuery(api, chosen)
      : { queryKey: ["provider-check", "unselected"], enabled: false }),
  });
  const models = check.data?.models ?? [];
  const offered = useId();

  const toList = () =>
    navigate({ to: "/s/$space/agents", params: { space: space.name } });
  const toOne = (id: string) =>
    navigate({
      to: "/s/$space/agents/$agent",
      params: { space: space.name, agent: id },
    });
  const back = (
    <Link to="/s/$space/agents" params={{ space: space.name }}>
      Back to agents
    </Link>
  );
  if (!was && !harnesses.length) {
    return (
      <Notice title="No harness available">
        <p>
          Ask your platform administrator to enable a harness before creating an
          agent.
        </p>
        {back}
      </Notice>
    );
  }
  if (providers.length === 0) {
    return (
      <Notice title="No model provider">
        <p>Connect a model provider before creating an agent.</p>
        <Link
          to="/s/$space/manage/providers/new"
          params={{ space: space.name }}
        >
          Register a model provider
        </Link>
        {back}
      </Notice>
    );
  }
  const draft: AgentDraft = {
    ...(!was && { space: space.name, harness }),
    name: name.trim(),
    description: description.trim(),
    instructions,
    provider,
    model: model.trim(),
    mcp_servers: used,
    a2ui,
    examples: examples.map((example) => example.trim()).filter(Boolean),
    // One that another client gave it stays until another is picked. The
    // agent keeps its bird when its name changes.
    look: (picked ?? was?.look) || birdOf(name.trim())?.look,
  };
  const wrong = {
    name: name.trim() ? undefined : "Give a name",
    model: model.trim() ? undefined : "Give a model",
  };
  const open = was?.open_sessions ?? 0;
  // Those that the agent has come first, where they stay as they are
  // turned on and off.
  const had = (id: string) => (was?.mcp_servers?.includes(id) ? 0 : 1);
  const found = servers
    .filter((server) => finds(sought, [server.name]))
    .toSorted((a, b) => had(a.id) - had(b.id) || byName(a, b));
  return (
    <Form
      kind="agent"
      title={was ? was.name : "New agent"}
      was={was}
      draft={draft}
      valid={!wrong.name && !wrong.model && !!chosen && !!harness}
      save={async () => {
        const saved = was
          ? await api.replaceAgent(was.id, draft, read.version)
          : await api.registerAgent(draft);
        await queryClient.invalidateQueries({
          queryKey: ["agents", space.name],
        });
        return saved;
      }}
      remove={
        was &&
        (async () => {
          await api.deleteAgent(was.id);
          await queryClient.invalidateQueries({
            queryKey: ["agents", space.name],
          });
        })
      }
      reread={
        was &&
        (() =>
          queryClient.fetchQuery({ ...agentQuery(api, was.id), staleTime: 0 }))
      }
      toList={toList}
      toOne={toOne}
      under={{
        title: was ? "Edit agent" : "New agent",
        aside: (
          <Preview
            bird={bird}
            name={name}
            description={description}
            model={model}
          />
        ),
        links: [
          <Link
            key="agents"
            to="/s/$space/agents"
            params={{ space: space.name }}
          >
            Agents
          </Link>,
          ...(was
            ? [
                <Link
                  key="agent"
                  to="/s/$space/agents/$agent"
                  params={{ space: space.name, agent: was.id }}
                >
                  {was.name}
                </Link>,
              ]
            : []),
        ],
      }}
      // From the form of an agent that is kept, back to the agent.
      close={was && (() => toOne(was.id))}
      users={[]}
      blocked={false}
      removing={
        open === 0
          ? "It has no open sessions."
          : open === 1
            ? "Its open session ends, and the session's sandbox is deleted."
            : `Its ${open} open sessions end, and their sandboxes are deleted.`
      }
    >
      {(tried) => (
        <>
          <h2 className={styles.group}>Identity</h2>
          <Field name="Name" wrong={tried ? wrong.name : undefined}>
            <TextInput
              aria-invalid={(tried && !!wrong.name) || undefined}
              placeholder="e.g. release-reviewer"
              value={name}
              onChange={({ currentTarget }) => setName(currentTarget.value)}
            />
          </Field>
          <Field
            name="Description"
            note="Shown to people here, and to A2A clients on its agent card"
          >
            <TextArea
              rows={2}
              placeholder="What does this agent do?"
              value={description}
              onChange={({ currentTarget }) =>
                setDescription(currentTarget.value)
              }
            />
          </Field>
          <Field
            name="Bird"
            group
            note={
              !bird
                ? "Its name gives it one, or pick it here"
                : worn.has(bird.look)
                  ? `${worn.get(bird.look)} looks the same. Other colors tell them apart.`
                  : picked || own
                    ? called(bird.bird)
                    : `${called(bird.bird)}, by its name`
            }
          >
            <BirdPicker picked={bird} worn={worn} onPick={pick} />
          </Field>
          <h2 className={styles.group}>Runtime</h2>
          <div className={styles.runtime}>
            <Field
              name="Harness"
              group
              note={
                was
                  ? "An agent's harness does not change"
                  : "What runs it. This cannot change later."
              }
            >
              <Select
                label="Harness"
                value={harness}
                choices={(was ? [was.harness] : harnesses).map((value) => ({
                  value,
                  name: value,
                }))}
                onChange={setHarness}
                disabled={was !== undefined}
              />
            </Field>
            <Field name="Model provider" group>
              <Select
                label="Model provider"
                value={provider}
                choices={providers.map(({ id, name }) => ({ value: id, name }))}
                onChange={setProvider}
              />
            </Field>
          </div>
          <Field
            name="Model"
            wrong={tried ? wrong.model : undefined}
            note={
              check.isPending
                ? "Loading models…"
                : models.length > 0
                  ? `The provider lists ${models.length === 1 ? "1 model" : `${models.length} models`}`
                  : "The provider does not list its models: give the model's ID"
            }
          >
            <TextInput
              aria-invalid={(tried && !!wrong.model) || undefined}
              placeholder="Choose one, or give its ID"
              list={offered}
              value={model}
              onChange={({ currentTarget }) => setModel(currentTarget.value)}
            />
            <datalist id={offered}>
              {models.map((listed) => (
                <option key={listed} value={listed} />
              ))}
            </datalist>
          </Field>
          {models.length > 0 && models.length <= 8 && (
            <div className={styles.models}>
              {models.map((m) => (
                <button
                  key={m}
                  type="button"
                  aria-pressed={model === m}
                  onClick={() => setModel(m)}
                >
                  {m}
                </button>
              ))}
            </div>
          )}
          <h2 className={styles.group}>Capabilities</h2>
          {servers.length > 0 && (
            <Field
              name={
                used.length === 0
                  ? "MCP servers"
                  : `MCP servers · ${used.length}`
              }
              note={
                used.length === 0
                  ? "The tools that it may use. It can do without."
                  : undefined
              }
              group
            >
              {servers.length > few && (
                <TextInput
                  aria-label="Find a server"
                  placeholder="Find a server"
                  value={sought}
                  onChange={({ currentTarget }) =>
                    setSought(currentTarget.value)
                  }
                />
              )}
              <ul className={styles.servers}>
                {!found.length && (
                  <li className={styles.none}>No matching servers</li>
                )}
                {found.map((server) => (
                  <li key={server.id}>
                    <label>
                      <input
                        type="checkbox"
                        checked={used.includes(server.id)}
                        onChange={({ currentTarget }) =>
                          setUsed(
                            currentTarget.checked
                              ? // In the order in which the space has them.
                                servers
                                  .map((other) => other.id)
                                  .filter(
                                    (id) =>
                                      id === server.id || used.includes(id),
                                  )
                              : used.filter((id) => id !== server.id),
                          )
                        }
                      />
                      <span>{server.name}</span>
                      <code>
                        {server.transport === "stdio"
                          ? [server.command, ...(server.args ?? [])].join(" ")
                          : server.url}
                      </code>
                    </label>
                  </li>
                ))}
              </ul>
            </Field>
          )}
          <div className={styles.toggle}>
            <span>
              A2UI
              <small>
                Lets the agent draw forms, tables and charts in the conversation
              </small>
            </span>
            <Switch label="A2UI" on={a2ui} onChange={setA2ui} />
          </div>
          <Field
            name="Instructions"
            note="Given to the agent before every turn"
          >
            <TextArea
              placeholder="What it is to do, what it must not, and how it answers"
              rows={8}
              value={instructions}
              onChange={({ currentTarget }) =>
                setInstructions(currentTarget.value)
              }
            />
          </Field>
          <Examples value={examples} onChange={setExamples} />
        </>
      )}
    </Form>
  );
}

// The card of the agent as it is written, with its bird. One that is still
// being named has none yet.
function Preview({
  bird,
  name,
  description,
  model,
}: {
  bird?: Plumage;
  name: string;
  description: string;
  model: string;
}) {
  return (
    <div className={styles.preview} aria-hidden>
      <AgentCard
        look={bird?.look}
        name={name.trim() || <span>Your agent</span>}
        description={description.trim()}
        model={model.trim()}
        state="awake"
      />
    </div>
  );
}
