---
title: Testing
description: What each level of tests checks, how to run them, and where a new test goes.
---

Each behavior is tested at the lowest level that can show it, so that the
fastest run that can catch a mistake catches it. The e2e covers only what
needs a cluster.

```bash
make lint          # formatters, linters and generated code
make test          # each part on its own, without a cluster
make test-harness  # the harness images, in containers with the runner
make e2e           # all parts together, in a kind cluster of its own
```

| Level | Command | What runs | What it checks |
| --- | --- | --- | --- |
| Lint | `make lint` | gofmt, go vet, rustfmt, clippy, and the check of the generated code. | The code is formatted, the linters pass, and the generated code is up to date. |
| Unit and component | `make test` | Each part on its own, with the test standing in for what it talks to. | The Supervisor, the CLI, the runner, the chart and the mock model server. |
| Harness | `make test-harness` | The harness images in containers, with the runner, against the mock model server. The tests are in `runner/tests/harness.rs`. | A harness and the runner work together. |
| e2e | `make e2e` | Aviary as the chart installs it, in a kind cluster that the run creates and deletes. The tests are in `test/e2e/`. | The parts work together, from a client to a sandbox and back. |

No test needs a model. The mock model server in `test/mock-llm` follows a
script: each message to a session is an instruction, such as `say done` or
`run ls`. It is also the tests' MCP server, whose tool a message calls with
`use`, and serves a Python package with an MCP server over stdio.

## `make test`

`make test` runs these targets in parallel. You can also run each on its
own.

| Target | What the tests run against |
| --- | --- |
| `test-supervisor` | The services in `test/compose.yaml`. The test starts and removes their containers. The tests in `supervisor/internal/app` run the whole Supervisor with fake sandboxes and runners from `internal/sandbox/sandboxtest`. |
| `test-cli` | The CLI against a fake API, and its conversations against an A2A agent that follows a script. |
| `test-runner` | The runner with `fake-harness`, a harness that does what its message says, sent requests as the Supervisor sends them. |
| `test-chart` | The chart rendered with its default values and with the values files in `test/chart`. Values that the chart must refuse are checked too. |
| `test-mock-llm` | The mock model server. |
| `test-docs` | The site build, which checks the links, and the requests and metrics that the reference names, against the Supervisor's. |

`TESTS` selects tests. It is passed to `go test` or `cargo test`:

```bash
make test-supervisor TESTS='-run TestApprovals ./supervisor/internal/app'
```

```bash
make test-runner TESTS=cancel
```

```bash
make test-harness HARNESSES=codex TESTS=instructions
```

## e2e

`make e2e` creates a cluster with the mock model server, installs Aviary with
the values in `test/e2e/values.yaml`, runs the tests, and deletes the
cluster if they pass. The tests run twice: without sign-in, and with the
users of the local Keycloak. After a failure, it keeps the cluster, with the
logs of the Supervisors and of Substrate in `.out/e2e/<cluster>`:

```bash
KUBECONFIG=.out/e2e/aviary-e2e/host.kubeconfig kubectl get pods --all-namespaces
```

`make e2e-run` runs the tests again on the kept cluster, and
`make e2e-down` deletes it. `E2E_CLUSTER` names the cluster, `aviary-e2e` by
default, and `E2E_HARNESSES` the harnesses to test. Each e2e cluster has its
own kubeconfig, and yours is not changed.
