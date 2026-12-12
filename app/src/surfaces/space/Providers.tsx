import {
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import {
  linkOptions,
  notFound,
  useNavigate,
  useParams,
} from "@tanstack/react-router";
import { useState } from "react";
import type {
  Agent,
  Provider,
  ProviderDraft,
  Versioned,
} from "../../client/api.ts";
import { among } from "../../shell/among.ts";
import { useApi, useMe, useSpace } from "../../shell/queries.ts";
import { editsIn } from "../../shell/roles.ts";
import { Field, TextInput } from "../../ui/Field.tsx";
import { agentsQuery } from "../agents/queries.ts";
import { providerCheckQuery } from "./checks.ts";
import { Answers, Form, Used } from "./Form.tsx";
import { latest, providerQuery, providersQuery } from "./queries.ts";
import { Registry } from "./Registry.tsx";
import { Headers, KeyField } from "./Values.tsx";
import { Carried, Facts, Kept, View } from "./View.tsx";
import {
  brief,
  filledOf,
  headersFrom,
  headersOf,
  kindsOf,
  valueOf,
  wrongName,
  wrongWith,
} from "./values.ts";

// The model providers of a space: each with where it is, how its key is
// kept, how many agents use it, and for the space's editors, who check it,
// whether it answers.
export function Providers() {
  const { space } = useParams({ from: "/window/s/$space/manage/providers" });
  const { provider: chosen } = useParams({ strict: false });
  const api = useApi();
  // The route found the space.
  const edits = editsIn(useMe(), useSpace()!);
  const providers = useSuspenseQuery(providersQuery(api, space)).data;
  const agents = useSuspenseQuery(agentsQuery(api, space)).data;
  return (
    <Registry
      title="Model providers"
      none="No model providers"
      finding="Find a provider"
      items={providers}
      known={(provider) => [provider.name, provider.url]}
      chosen={chosen}
      adds={
        edits
          ? linkOptions({
              to: "/s/$space/manage/providers/new",
              params: { space },
              ...among,
            })
          : undefined
      }
      line={(provider) => ({
        to: linkOptions({
          to: "/s/$space/manage/providers/$provider",
          params: { space, provider: provider.id },
          ...among,
        }),
        what: (
          <>
            <code>{provider.url}</code> ·{" "}
            {brief(provider.api_key, provider.auth)}
          </>
        ),
        how: (
          <>
            <Used agents={usersOf(provider, agents)} />
            {edits && <Answering provider={provider} />}
          </>
        ),
      })}
    />
  );
}

function usersOf(provider: Provider, agents: Agent[]): Agent[] {
  return agents.filter((agent) => agent.provider === provider.id);
}

// Whether the provider answers, as a check of it finds.
function Answering({ provider }: { provider: Provider }) {
  return (
    <Answers
      check={useQuery(providerCheckQuery(useApi(), provider))}
      listed="models"
    />
  );
}

// A provider that is not registered yet, for the person to fill in.
export function NewProvider() {
  return <ProviderForm key="new" />;
}

// The provider of the address. The space's editors change it, as it was
// read when the form opened: what others change of it since is found when
// the person saves. The others read it as it is now.
export function OneProvider() {
  const { space, provider } = useParams({
    from: "/window/s/$space/manage/providers/$provider",
  });
  const api = useApi();
  const read = useSuspenseQuery(providerQuery(api, provider));
  const listed = useSuspenseQuery(providersQuery(api, space));
  // The route found the space.
  const edits = editsIn(useMe(), useSpace()!);
  if (edits) {
    return (
      <ProviderForm key={`${provider}:${read.data.version}`} read={read.data} />
    );
  }
  const now = latest(listed, read);
  // It was deleted while it was read.
  if (!now) throw notFound();
  return <ProviderView provider={now} />;
}

// A provider for those who read it: where it is, and what the requests to
// it carry.
function ProviderView({ provider }: { provider: Provider }) {
  const navigate = useNavigate();
  const agents = useSuspenseQuery(agentsQuery(useApi(), provider.space)).data;
  return (
    <View
      title={provider.name}
      close={() =>
        void navigate({
          to: "/s/$space/manage/providers",
          params: { space: provider.space },
          ...among,
        })
      }
      users={usersOf(provider, agents)}
      id={provider.id}
      at={provider.updated_at}
    >
      <dt>URL</dt>
      <dd>
        <code>{provider.url}</code>
      </dd>
      <dt>Key</dt>
      <dd>
        <Kept value={provider.api_key} auth={provider.auth} />
      </dd>
      <dt>Headers</dt>
      <dd>
        <Carried headers={provider.headers} />
      </dd>
    </View>
  );
}

// The form of a provider: its name, where it is, its key and its headers.
function ProviderForm({ read }: { read?: Versioned<Provider> }) {
  // The route found the space.
  const space = useSpace()!;
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const was = read?.value;
  const agents = useSuspenseQuery(agentsQuery(api, space.name)).data;
  const users = was ? usersOf(was, agents) : [];
  const store = space.secret_provider !== undefined;

  const [name, setName] = useState(was?.name ?? "");
  const [url, setUrl] = useState(was?.url ?? "");
  const [key, setKey] = useState(() => filledOf(was?.api_key, was?.auth));
  const [headers, setHeaders] = useState(() => headersOf(was?.headers));
  const draft: ProviderDraft = {
    ...(!was && { space: space.name }),
    name: name.trim(),
    url: url.trim(),
    headers: headersFrom(headers),
    api_key: valueOf(key),
    ...(key.kind === "sender" && { auth: "user_token" }),
  };
  const wrong = {
    name: name.trim() ? undefined : "Give a name",
    url: url.trim() ? undefined : "Give a URL",
  };
  const listed = () =>
    queryClient.invalidateQueries({ queryKey: ["providers", space.name] });
  return (
    <Form
      kind="model provider"
      title={was ? was.name : "New model provider"}
      was={was}
      draft={draft}
      valid={
        !wrong.name &&
        !wrong.url &&
        !wrongWith(key) &&
        headers.every((header) => !wrongName(header.name) && !wrongWith(header))
      }
      listed="models"
      // One that is kept is checked with the values that it keeps.
      check={() => api.checkProvider({ ...draft, ...(was && { id: was.id }) })}
      save={async () => {
        const saved = was
          ? await api.replaceProvider(was.id, draft, read.version)
          : await api.registerProvider(draft);
        await listed();
        return saved;
      }}
      remove={
        was &&
        (async () => {
          await api.deleteProvider(was.id);
          await listed();
        })
      }
      reread={
        was &&
        (() =>
          queryClient.fetchQuery({
            ...providerQuery(api, was.id),
            staleTime: 0,
          }))
      }
      toList={() =>
        navigate({
          to: "/s/$space/manage/providers",
          params: { space: space.name },
          ...among,
        })
      }
      toOne={(id) =>
        navigate({
          to: "/s/$space/manage/providers/$provider",
          params: { space: space.name, provider: id },
          ...among,
        })
      }
      users={users}
      // An agent's model is a provider's.
      blocked={users.length > 0}
      removing="Its key and headers go with it."
    >
      {(tried) => (
        <>
          <Field name="Name" wrong={tried ? wrong.name : undefined}>
            <TextInput
              aria-invalid={(tried && !!wrong.name) || undefined}
              value={name}
              onChange={({ currentTarget }) => setName(currentTarget.value)}
            />
          </Field>
          <Field name="URL" wrong={tried ? wrong.url : undefined}>
            <TextInput
              aria-invalid={(tried && !!wrong.url) || undefined}
              placeholder="https://api.openai.com/v1"
              value={url}
              onChange={({ currentTarget }) => setUrl(currentTarget.value)}
            />
          </Field>
          <KeyField
            value={key}
            onChange={setKey}
            was={was && filledOf(was.api_key, was.auth).kind}
            store={store}
            tried={tried}
          />
          <Headers
            headers={headers}
            onChange={setHeaders}
            were={kindsOf(was?.headers)}
            store={store}
            tried={tried}
          />
          {was && <Facts users={users} id={was.id} at={was.updated_at} />}
        </>
      )}
    </Form>
  );
}
