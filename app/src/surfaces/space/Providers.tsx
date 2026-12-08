import {
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { Link, Outlet, useNavigate, useParams } from "@tanstack/react-router";
import { Plus, Search } from "lucide-react";
import { useState } from "react";
import type {
  Agent,
  Provider,
  ProviderDraft,
  Versioned,
} from "../../client/api.ts";
import { useApi, useSpace } from "../../shell/queries.ts";
import { Field, TextInput } from "../../ui/Field.tsx";
import { Icon } from "../../ui/Icon.tsx";
import sheet from "../../ui/sheet.module.css";
import { agentsQuery } from "../agents/queries.ts";
import { providerCheckQuery } from "./checks.ts";
import { among } from "./among.ts";
import { Answers, Form, Used } from "./Form.tsx";
import { providerQuery, providersQuery } from "./queries.ts";
import styles from "./Registry.module.css";
import { Facts, Headers, KeyField } from "./Values.tsx";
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

const names = new Intl.Collator(undefined, {
  sensitivity: "base",
  numeric: true,
});

// The model providers of a space, in the order of their names: each with
// where it is, how its key is kept, how many agents use it, and whether it
// answers. The one that is chosen, or a new one, is beside the list.
export function Providers() {
  const { space } = useParams({ from: "/window/s/$space/manage/providers" });
  const { provider: chosen } = useParams({ strict: false });
  const api = useApi();
  const providers = useSuspenseQuery(providersQuery(api, space)).data;
  const agents = useSuspenseQuery(agentsQuery(api, space)).data;
  const [sought, setSought] = useState("");
  const shown = providers
    .filter((provider) =>
      `${provider.name}\n${provider.url}`
        .toLowerCase()
        .includes(sought.trim().toLowerCase()),
    )
    .toSorted(
      (a, b) => names.compare(a.name, b.name) || a.id.localeCompare(b.id),
    );
  return (
    <div className={styles.both}>
      <section
        className={`${sheet.sheet} ${styles.list}`}
        aria-label="Model providers"
      >
        <header className={styles.head}>
          <h1>Model providers</h1>
          {providers.length > 0 && (
            <span className={styles.count}>{providers.length}</span>
          )}
          <span className={styles.tools}>
            <Link
              to="/s/$space/manage/providers/new"
              params={{ space }}
              {...among}
              className={styles.new}
            >
              <Icon glyph={Plus} />
              New
            </Link>
          </span>
        </header>
        {/* A space with a few needs nothing to find one with. */}
        {providers.length > 7 && (
          <label className={styles.find}>
            <Icon glyph={Search} />
            <input
              aria-label="Find a provider"
              placeholder="Find"
              value={sought}
              onChange={({ currentTarget }) => setSought(currentTarget.value)}
            />
          </label>
        )}
        {providers.length === 0 ? (
          <p className={styles.none}>No model providers</p>
        ) : shown.length === 0 ? (
          <p className={styles.none}>None found</p>
        ) : (
          <ul className={styles.rows}>
            {shown.map((provider) => (
              <li key={provider.id}>
                <Link
                  to="/s/$space/manage/providers/$provider"
                  params={{ space, provider: provider.id }}
                  {...among}
                  aria-current={provider.id === chosen ? "true" : undefined}
                >
                  <span className={styles.what}>
                    <b>{provider.name}</b>
                    <span>
                      <code>{provider.url}</code> ·{" "}
                      {brief(provider.api_key, provider.auth)}
                    </span>
                  </span>
                  <span className={styles.how}>
                    <Used agents={usersOf(provider, agents)} />
                    <Answering provider={provider} />
                  </span>
                </Link>
              </li>
            ))}
          </ul>
        )}
      </section>
      <Outlet />
    </div>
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

// The provider of the address, for the person to change. It is as it was
// read when the form opened: what others change of it since is found when
// the person saves.
export function EditProvider() {
  const { provider } = useParams({
    from: "/window/s/$space/manage/providers/$provider",
  });
  const read = useSuspenseQuery(providerQuery(useApi(), provider)).data;
  return <ProviderForm key={`${provider}:${read.version}`} read={read} />;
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
