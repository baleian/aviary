---
title: Testing
description: What each level of tests checks, how to run them, and where a new test goes.
---

Each behavior is tested at the lowest level that can show it, so that the
fastest run that can catch a mistake catches it. The e2e covers only what
needs a cluster.

```sh
make lint          # formatters, linters and generated code
make test          # each component on its own, without a cluster
make test-harness  # the harness images, in containers with a session's runner
make e2e           # all components together, in a kind cluster of its own
```

| Level | Command | What runs | What it checks |
| --- | --- | --- | --- |
| Lint | `make lint` | gofmt, go vet, rustfmt, clippy and the sqlc check of the generated code; Prettier, oxlint and the TypeScript compiler for `web/`; Prettier for the code in `docs/`. | The code is formatted, the linters pass, and the generated code is up to date. |
| Unit and component | `make test` | Each part on its own, with the test standing in for what it talks to. | What each part does: the Supervisor, the runner, the chart, the mock model server, the code in `web/`, the server in the web UI's image, and the documentation: its links, and the requests and metrics in its reference. |
| Harness | `make test-harness` | The harness images in containers, each with the runner mounted from its image, against the mock model server. The tests are in `runner/tests/harness.rs`. | A harness and the runner work together: sessions, tools, the tools of MCP servers, cancellation, failures, what the agent installs, and what the harness requests from outside. |
| e2e | `make e2e` | Aviary as the chart installs it, on Agent Substrate, in a kind cluster that the run creates and deletes: first on PostgreSQL and Valkey, then moved to MySQL, Redis and Keycloak. The tests are in `test/e2e/`. | The parts work together: a turn from the API to its session's sandbox and back, sessions that sleep and wake, what a sandbox can reach and the secrets that the egress gateway puts into its requests, the tools of MCP servers, a message to an agent over A2A, ending a session, losing a sandbox, and turns while the Supervisors are replaced. After the move, the tests that depend most on the database, the event log and the identity provider run again. |

No test needs a model. The mock model server in `test/mock-llm` follows a
script: each message to a session is an instruction, such as `say done` or
`run ls`. It is also the tests' MCP server, and a message calls its tool
with `use`.

[What you need](./development.md#what-you-need) lists the tools that these
targets need on the host. `make e2e` creates its own cluster and deletes it
when the tests pass, so it does not touch the cluster of `make cluster-up`.

## `make test`

`make test` runs these targets in parallel. You can also run each on its
own. The containers that the tests start are named after the checkout's
directory, so several checkouts on one machine can run their tests at once.
A run that is interrupted leaves its containers, which the next run in the
same checkout replaces.

| Target | Directory | What the tests run against |
| --- | --- | --- |
| `test-supervisor` | `supervisor/` | Session sandboxes from `internal/sandbox/sandboxtest`, kept in memory the way Substrate keeps them, each with a runner that the test plays. The Substrate client is tested against an in-memory Substrate API. The test plays the API client and the egress gateway, and serves the endpoints of providers and MCP servers. The tests in `supervisor/app` run the whole Supervisor, with several replicas where it matters, and with the store and the event log in memory; the other directories test single packages. Plugins are tested against the real products, in containers that the run starts and removes: PostgreSQL and MySQL, Valkey and Redis, and OpenBao as a secret store. `supervisor/store/storetest` and `supervisor/events/eventstest` are the suites that every store and every event log must pass, the in-memory ones included. |
| `test-plugin` | `test/plugin/` | A Supervisor built outside its module, with in-memory plugins of its own. It passes the store and event log suites, and has exactly the plugins that it lists. |
| `test-runner` | `runner/` | The tests in `tests/`, other than `harness.rs`, run the runner with `fake-harness`, a harness that does what its message says, and send it requests as the Supervisor does: the turns of a session, and the files of its messages and its workspace. The unit tests in `src/` test its functions. |
| `test-chart` | `test/chart/` | The chart rendered with its default values and with the values files in the directory. Values that the chart must refuse are checked too. |
| `test-mock-llm` | `test/mock-llm/` | The mock model server. |
| `test-web` | `web/` | Node.js, with the API answered in memory, and the screens in a DOM without a browser. The tests are next to the code, in `*.test.ts` and `*.test.tsx`. |
| `test-docs` | `docs/`, `test/docs/` | The site build, which fails if a link leads to a page or a heading that does not exist. The tests compare the requests and the metrics that the reference names with those of the Supervisor. |
| `test-web-server` | `test/web/` | The server of the web UI's image, nginx, with the image's configuration: once in front of an API, and once on its own. The test plays the browser and the API. |

`TESTS` selects tests. It is passed to `go test`, `cargo test` or Vitest:

```sh
make test-supervisor TESTS='-run TestQueue ./app'
make test-supervisor TESTS='-run TestStore/EndTurn ./store/postgres'
make test-runner TESTS=cancel
make test-web TESTS=client
make test-harness TESTS=instructions
make test-harness HARNESS_IMAGES=aviary-harness-codex:dev
```

`HARNESS_IMAGES`, in the last line, selects the harness images to test.
Images built outside this repository are tested the same way; see
[Harness images](../operate/harness-images.md).

## e2e

`make e2e` runs the e2e in two parts, in one cluster:

1. `make e2e-up` creates the cluster, set up like the local cluster with
   Agent Substrate, PostgreSQL and Valkey, plus the mock model server and an
   OpenBao secret store, in which a test keeps a provider key.
   `make e2e-run` runs `TestAviary`: every test that needs no identity
   provider.
2. `make e2e-move` moves the installation to MySQL, Redis and Keycloak,
   which are installed while the first part runs, and deletes PostgreSQL
   and Valkey. The chart upgrade migrates MySQL and starts the Supervisors
   on it, and they authenticate requests with Keycloak. `make e2e-run` then
   runs `TestMoved`: the tests that depend most on the database, the event
   log and the identity provider, with the tokens of Keycloak users, and a
   test of what each user may do. The plugin tests cover the rest against
   each product.

`make e2e-down` then deletes the cluster. The tests read the sandboxes from
Substrate's API. `E2E_CLUSTER` names the cluster for all these targets, and
defaults to `aviary-e2e`. Clusters with different names are independent, so
several e2e runs can run at once. Each cluster has its own kubeconfig, and
yours is not changed.

If a test fails, the cluster is kept, and the logs of the Supervisors, the
state metrics and Substrate, the pods, and the cluster events are written to
`.out/e2e/<cluster>`. The cluster's kubeconfig is there too, until
`make e2e-down` deletes the cluster:

```sh
KUBECONFIG=.out/e2e/aviary-e2e/host.kubeconfig kubectl get pods --all-namespaces
```

`make e2e-run` runs the tests of the part that the installation is in
again, or some of them:

```sh
make e2e-run TESTS='-run "TestAviary/(the_installation|turns)/a_turn_is_cancelled"'
make e2e-run TESTS='-run "TestAviary/(the_installation|a_turn_waits)"'
```

Keep the first test in the pattern: it waits until a new cluster runs turns,
and nothing else runs if it fails. The tests that run in parallel are one
level below `turns` and `surfaces`.

Tests that depend on the harness run for each harness in `E2E_HARNESSES`;
the others run with the first one.

A test must end the sessions that it creates, as `agent.session` in
`test/e2e/e2e_test.go` does: a session's sandbox and its snapshot stay until
the session ends, and the workers have room for only so many.

`test/e2e/values.yaml` shortens the idle time after which a session sleeps,
so that the tests see sessions sleep and wake without a long wait. It also
shortens how long a snapshot stays on its node, so that a session that
sleeps longer wakes from the object storage. A turn that wakes its session
waits for its sandbox to be restored from the snapshot.

## Writing a test

- Put it at the lowest level that can show the behavior. An e2e test is for
  what no single part can show.
- A test creates what it needs and shares nothing: each Supervisor test has
  its own records, each harness test its own network and home, and each e2e
  test its own project. This lets the tests run in parallel, and the
  Supervisor tests in random order.
- Wait for a condition, with a deadline. Do not sleep for as long as it
  usually takes.
- A test that cannot reach what it needs fails instead of skipping: a
  skipped test looks like one that passed.
- A fix comes with a test that fails without it.
