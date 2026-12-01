# Per-checkout settings: NAME=value lines in .env, which Git ignores. They
# override the environment and are exported to the commands that make runs.
ifneq ($(wildcard .env),)
include .env
export $(shell sed -n 's/^\([A-Za-z_][A-Za-z0-9_]*\) *=.*/\1/p' .env)
endif

# The public registries that images come from. Where one is unreachable, set
# it to a mirror in .env, the environment or the command line: a registry
# host with an optional path, such as mirror.example.com/docker-hub.
DOCKER_IO ?= docker.io
GCR_IO ?= gcr.io
GHCR_IO ?= ghcr.io
QUAY_IO ?= quay.io
REGISTRY_K8S_IO ?= registry.k8s.io
export DOCKER_IO GCR_IO
# The Agent Substrate repository, or a mirror that serves its tag archives
# at the same paths.
SUBSTRATE_REPO ?= https://github.com/agent-substrate/substrate
# The host of gVisor's public bucket, gs://gvisor, or a mirror that serves
# the bucket at the same paths. make gvisor downloads the releases that the
# sandboxes run in from it.
STORAGE_GOOGLEAPIS_COM ?= https://storage.googleapis.com

CLUSTER := aviary
KIND_CONFIG ?= hack/kind/cluster.yaml
# A directory on this machine where the local cluster keeps its volumes and
# the Secrets their data depends on, so that a new cluster continues with the
# last one's data. When empty, the data is deleted with the cluster.
DATA ?=
# The e2e runs in its own cluster. Clusters with different names can run the
# e2e at the same time.
E2E_CLUSTER ?= aviary-e2e
E2E_OUT := .out/e2e/$(E2E_CLUSTER)
E2E_KUBECONFIG := $(CURDIR)/$(E2E_OUT)/host.kubeconfig
# When make is run with an e2e target, every target in that run works on the
# e2e cluster. That cluster binds no host port, keeps no data and has its own
# kubeconfig: kind locks the kubeconfig it writes, and the user's kubeconfig
# stays untouched.
E2E := $(filter e2e e2e-up e2e-move e2e-run e2e-down,$(MAKECMDGOALS))
ifneq ($(E2E),)
CLUSTER := $(E2E_CLUSTER)
KIND_CONFIG := hack/kind/e2e-cluster.yaml
override DATA :=
export KUBECONFIG := $(E2E_KUBECONFIG)
endif
KEPT := $(abspath $(patsubst ~/%,$(HOME)/%,$(DATA)))
NODE_IMAGE := $(DOCKER_IO)/kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5
# The Agent Substrate release that deploy/charts/substrate and the
# substrate-keys image are built from. Its source archive is verified
# against the checksum and is not kept in the repository.
SUBSTRATE := v1.0.1
SUBSTRATE_SHA256 := a5ac0caa5e2bde5a0f8acd478db1b07a1b8f4942f594d570186dc0a5cd84cddb
SUBSTRATE_SOURCE := .out/substrate-$(SUBSTRATE).tar.gz
SUBSTRATE_OUT := .out/substrate-$(SUBSTRATE)
# The Substrate chart, packaged among the Aviary chart's dependencies.
SUBSTRATE_CHART := deploy/charts/aviary/charts/substrate-$(shell sed -n 's/^version: //p' deploy/charts/substrate/Chart.yaml).tgz
# Substrate's values for the local cluster: its database connection strings.
SUBSTRATE_VALUES := .out/$(CLUSTER)-substrate.yaml
# Values that name the cluster's harness and runner images in its registry,
# by digest.
HARNESS_VALUES := .out/$(CLUSTER)-harnesses.yaml
GO_IMAGE := $(DOCKER_IO)/library/golang:1.27.4-trixie@sha256:b54b2639de8c1bfe538ec5ffc45f29b1932235ac5f6d63c059853646677112d9
SQLC_IMAGE := $(DOCKER_IO)/sqlc/sqlc:1.31.1@sha256:70f53171d27b2424e9358869975455a6e955a5aa8e58a998a270a6e34e525537

# The A2UI agent SDK, bundled for the runner.
RUNNER_A2UI := runner/a2ui/dist/a2ui.js

SUPERVISOR_IMAGE := aviary-supervisor:dev
RUNNER_IMAGE := aviary-runner:dev
HARNESS_BASE_IMAGE := aviary-harness-base:dev
OPENCODE_IMAGE := aviary-harness-opencode:dev
CODEX_IMAGE := aviary-harness-codex:dev
CLAUDE_CODE_IMAGE := aviary-harness-claude-code:dev
MOCK_LLM_IMAGE := aviary-mock-llm:dev
SUBSTRATE_KEYS_IMAGE := aviary-substrate-keys:dev
WEB_IMAGE := aviary-web:dev
# Images that test-harness tests, for example
# make test-harness HARNESS_IMAGES=<image>
HARNESS_IMAGES ?= $(OPENCODE_IMAGE) $(CODEX_IMAGE) $(CLAUDE_CODE_IMAGE)
# Image builds take the registry mirrors and, if set in the environment, the
# package mirrors: GOPROXY, NPM_CONFIG_REGISTRY, CRATES_IO for crates.io and
# DEB_DEBIAN_ORG for http://deb.debian.org.
BUILD := docker build $(addprefix --build-arg ,DOCKER_IO GCR_IO GOPROXY NPM_CONFIG_REGISTRY CRATES_IO DEB_DEBIAN_ORG)

KUBECTL := kubectl --context kind-$(CLUSTER)
HELM := helm --kube-context kind-$(CLUSTER)
# With DATA, every node mounts DATA/volumes where the cluster makes its
# volumes, and the Secrets the data depends on are kept in DATA/secrets.
# KEPT_MOUNTS adds the mount to each node of a kind configuration.
# KEPT_SECRET, given a Secret's name, applies the kept copy before a target
# would create a new Secret; KEEP_SECRET, given its name and namespace,
# saves it.
ifneq ($(KEPT),)
KEPT_MOUNTS := awk -v volumes='$(KEPT)/volumes' '{ print } /^  - role:/ { printf "    extraMounts:\n      - {hostPath: \"%s\", containerPath: /var/local-path-provisioner}\n", volumes }'
KEPT_SECRET = [ ! -e '$(KEPT)/secrets/$(1).json' ] || $(KUBECTL) apply --filename '$(KEPT)/secrets/$(1).json'
KEEP_SECRET = secret=$$($(KUBECTL) get secret $(1) --namespace $(2) --output json) && \
	(umask 077 && printf '%s\n' "$$secret" | \
		jq '{apiVersion, kind, type, data, metadata: {name: .metadata.name, namespace: .metadata.namespace}}' > '$(KEPT)/secrets/$(1).json')
endif
# The registries that have a mirror, as registry=mirror, for the cluster's
# nodes.
NODE_MIRRORS := $(filter-out docker.io=docker.io gcr.io=gcr.io ghcr.io=ghcr.io quay.io=quay.io registry.k8s.io=registry.k8s.io, \
	docker.io=$(DOCKER_IO) gcr.io=$(GCR_IO) ghcr.io=$(GHCR_IO) quay.io=$(QUAY_IO) registry.k8s.io=$(REGISTRY_K8S_IO))
# The harnesses that the e2e tests. The first also runs the tests that do not
# depend on a harness.
E2E_HARNESSES ?= opencode codex claude-code
# Runs Go in a container, so the host needs no Go toolchain. The arguments
# are the module directory and extra docker options. The aviary-go volume
# caches modules and builds, and GOPROXY is passed on from the environment.
IN_GO = docker run --rm --user $$(id -u):$$(id -g) --env HOME=/tmp --env GOCACHE=/go/cache --env GOPROXY \
	--volume aviary-go:/go --volume $(CURDIR):/src --workdir /src/$(1) $(2) $(GO_IMAGE)
GO = $(call IN_GO,$(1),$(2)) go
GO_TEST := test -race -shuffle=on -count=1 -timeout 2m
SQLC_RUN := docker run --rm --user $$(id -u):$$(id -g) \
	--volume $(CURDIR)/supervisor:/src --workdir /src $(SQLC_IMAGE)
# With CRATES_IO, Cargo takes crates.io packages from that registry.
CARGO := cargo$(if $(CRATES_IO), --config 'source.crates-io.replace-with="mirror"' --config 'source.mirror.registry="$(CRATES_IO)"')
RENDER := helm template aviary deploy/charts/aviary --namespace aviary-system --values test/chart/required.yaml
NGINX_IMAGE = $(DOCKER_IO)/$(shell sed -n 's/^FROM [^ ]*\/\(nginxinc[^ ]*\).*/\1/p' images/web/Dockerfile)
# A number for this checkout. The services that its tests start are named
# with it, so that checkouts on one machine can run their tests at the same
# time.
CHECKOUT := $(shell pwd -P | cksum | cut -d ' ' -f 1)
# The web server tests act as the API behind the server.
WEB_SERVERS = NGINX_IMAGE=$(NGINX_IMAGE) docker compose --file test/web/compose.yaml --project-name aviary-test-web-$(CHECKOUT)
AMONG_WEB_SERVERS := --network aviary-test-web-$(CHECKOUT)_default --env AVIARY_TEST_WEB=1 --network-alias api.test
SERVICES := docker compose --file test/compose.yaml --project-name aviary-test-supervisor-$(CHECKOUT)
IN_SERVICES := --network aviary-test-supervisor-$(CHECKOUT)_default \
	--env AVIARY_TEST_POSTGRES_URL=postgres://postgres:test@database-postgres:5432/postgres \
	--env AVIARY_TEST_MYSQL_URL=mysql://root:test@database-mysql:3306/ \
	--env AVIARY_TEST_VALKEY_URL=valkey://default:test@events-valkey:6379 \
	--env AVIARY_TEST_REDIS_URL=redis://default:test@events-redis:6379 \
	--env AVIARY_TEST_SECRET_STORE_URL=http://secret-store:8200

.PHONY: sqlc lint test test-supervisor test-plugin test-runner test-mock-llm test-web test-web-server test-chart test-docs test-harness chart cluster-up cluster-down substrate postgres mysql valkey redis openbao vault keycloak headlamp grafana web web-dev docs docs-dev build images secrets deploy gvisor e2e e2e-up e2e-move e2e-run e2e-down

# Generates the Go code of the SQL queries. Run it after changing a query or
# a migration.
sqlc:
	$(SQLC_RUN) generate

# Checks formatting, runs the linters, and checks that the generated code is
# up to date.
lint: web/node_modules/.package-lock.json docs/node_modules/.package-lock.json $(RUNNER_A2UI)
	@files=$$($(call IN_GO) gofmt -l supervisor test) || exit 1; \
		[ -z "$$files" ] || { echo "gofmt would change these files:"; echo "$$files"; exit 1; }
	for module in supervisor test test/mock-llm test/plugin; do $(call GO,$$module) vet ./... || exit 1; done
	cargo fmt --all --check
	$(CARGO) clippy --locked --all-targets -- --deny warnings
	$(SQLC_RUN) diff
	cd web && npm run lint
	cd docs && npm run lint

# Runs the tests that need no cluster, except test-harness, in parallel.
# TESTS narrows a single target, for example
# make test-supervisor TESTS='-run TestStore/EndTurn ./store/postgres'
# make test-runner TESTS=cut
test:
	$(MAKE) --jobs $(if $(filter output-sync,$(.FEATURES)),--output-sync=target) test-supervisor test-plugin test-runner test-mock-llm test-web test-web-server test-chart test-docs

test-supervisor: TESTS ?= ./...
test-supervisor:
	$(SERVICES) up --detach --wait --force-recreate
	$(call GO,supervisor,$(IN_SERVICES)) $(GO_TEST) $(TESTS); \
		status=$$?; $(SERVICES) down --volumes; exit $$status

# Builds the Supervisor from another module with its own plugins.
test-plugin: TESTS ?= ./...
test-plugin:
	$(call GO,test/plugin) $(GO_TEST) $(TESTS)

test-runner: $(RUNNER_A2UI)
	$(CARGO) test --locked --package aviary-runner $(TESTS)

test-mock-llm: TESTS ?= ./...
test-mock-llm:
	$(call GO,test/mock-llm) $(GO_TEST) $(TESTS)

test-web: web/node_modules/.package-lock.json
	cd web && npm test -- $(TESTS)

# Builds the documentation, which checks the links between its pages, and
# checks that the reference names exactly the Supervisor's requests and
# metrics.
test-docs: TESTS ?= ./docs/...
test-docs: docs
	$(call GO,test) $(GO_TEST) $(TESTS)

# Lints and renders the chart with the default and required values, with each
# values file in test/chart and with an existing claim for the store's volume,
# checks the output, and checks that invalid values are refused.
test-chart: TESTS ?= ./chart/...
test-chart: $(SUBSTRATE_CHART)
	helm lint --strict --quiet deploy/charts/aviary --values test/chart/required.yaml
	mkdir -p .out/chart
	$(RENDER) > .out/chart/default.yaml
	$(RENDER) --values test/chart/set.yaml > .out/chart/set.yaml
	$(RENDER) --values test/chart/large.yaml > .out/chart/large.yaml
	$(RENDER) --values test/chart/substrate.yaml > .out/chart/substrate.yaml
	$(RENDER) --set substrate.store.volume.existingClaim=objects \
		--set substrate.store.volume.accessMode=ReadWriteMany > .out/chart/claim.yaml
	! $(RENDER) --set substrate.store.volume.accessMode=ReadOnlyMany > /dev/null 2>&1
	! $(RENDER) --set runtime.harnesses.opencode.image=aviary-harness-opencode:dev > /dev/null 2>&1
	! $(RENDER) --set runtime.harnesses.opencode.image=registry.example.com/opencode@sha256:5555555555555555555555555555555555555555555555555555555555555555 > /dev/null 2>&1
	! $(RENDER) --set substrate.objectStorage.location=gs://bucket/ > /dev/null 2>&1
	! $(RENDER) --set substrate.gvisor.location=https://mirror.example.com/gvisor > /dev/null 2>&1
	$(call GO,test,--env AVIARY_TEST_RENDERED=/src/.out/chart) $(GO_TEST) $(TESTS)

# Runs the web UI image's server with the image's configuration, in front of
# an API and alone, and sends it requests. Two pages and a file stand in for
# the web UI.
test-web-server: TESTS ?= ./web/...
test-web-server:
	mkdir -p .out/web/assets
	echo '<!doctype html><title>the web UI</title>' > .out/web/index.html
	echo '<!doctype html><title>a frame</title>' > .out/web/sandbox.html
	printf '%4096s' '' > .out/web/assets/app.js
	$(WEB_SERVERS) up --detach --force-recreate
	$(call GO,test,$(AMONG_WEB_SERVERS)) $(GO_TEST) $(TESTS); \
		status=$$?; [ $$status = 0 ] || $(WEB_SERVERS) logs --no-color --tail 40; \
		$(WEB_SERVERS) down --volumes; exit $$status

# Tests the harness images in containers, without a cluster. Only a few run
# at a time, since each harness needs a lot of memory.
test-harness: build $(RUNNER_A2UI)
	AVIARY_HARNESS_IMAGES="$(HARNESS_IMAGES)" AVIARY_RUNNER_IMAGE=$(RUNNER_IMAGE) AVIARY_MODEL_IMAGE=$(MOCK_LLM_IMAGE) $(CARGO) test --locked --package aviary-runner --test harness -- \
		--ignored --test-threads 3 $(TESTS)

$(SUBSTRATE_SOURCE):
	mkdir -p $(@D)
	curl --fail --silent --show-error --location --output $@.new \
		$(SUBSTRATE_REPO)/archive/refs/tags/$(SUBSTRATE).tar.gz
	openssl dgst -sha256 -r $@.new | grep -q '^$(SUBSTRATE_SHA256) ' || \
		{ echo "The checksum of $@.new is not $(SUBSTRATE_SHA256)." >&2; exit 1; }
	mv $@.new $@

$(SUBSTRATE_OUT)/source/go.mod: $(SUBSTRATE_SOURCE)
	mkdir -p $(SUBSTRATE_OUT)/source
	tar --extract --gzip -m --file $< --directory $(SUBSTRATE_OUT)/source --strip-components 1

# Generates the Substrate chart's templates and CRDs from the release's
# manifests, which the chart's kustomize directory patches and helm.awk fills
# with the chart's values.
deploy/charts/substrate/templates/upstream.yaml: $(SUBSTRATE_OUT)/source/go.mod deploy/charts/substrate/kustomize/kustomization.yaml deploy/charts/substrate/kustomize/helm.awk
	mkdir -p $(SUBSTRATE_OUT)/render/upstream deploy/charts/substrate/crds
	cp -R $(SUBSTRATE_OUT)/source/manifests/ate-install/. $(SUBSTRATE_OUT)/render/upstream
	cp deploy/charts/substrate/kustomize/kustomization.yaml $(SUBSTRATE_OUT)/render
	cp $(SUBSTRATE_OUT)/source/manifests/ate-install/generated/ate.dev_*.yaml deploy/charts/substrate/crds
	kubectl kustomize --load-restrictor LoadRestrictionsNone $(SUBSTRATE_OUT)/render | \
		awk -f deploy/charts/substrate/kustomize/helm.awk > $@.new
	mv $@.new $@

$(SUBSTRATE_CHART): deploy/charts/substrate/templates/upstream.yaml $(wildcard deploy/charts/substrate/*.yaml deploy/charts/substrate/templates/*)
	helm package deploy/charts/substrate --destination $(@D)

# Packages the chart, with the Substrate chart, as .out/aviary-<version>.tgz.
chart: $(SUBSTRATE_CHART)
	helm package deploy/charts/aviary --destination .out

# Installs the web UI's packages at the versions in web/package-lock.json.
web/node_modules/.package-lock.json: web/package-lock.json
	cd web && npm ci

# Installs the documentation's packages at the versions in
# docs/package-lock.json.
docs/node_modules/.package-lock.json: docs/package-lock.json
	cd docs && npm ci

# Bundles the A2UI agent SDK for the runner, from the packages in
# runner/a2ui/package-lock.json, and generates from the agent catalogs the
# skill that teaches agents to draw.
$(RUNNER_A2UI): runner/a2ui/node_modules/.package-lock.json web/src/a2ui/agent-catalogs.json $(wildcard runner/a2ui/*.js runner/a2ui/*.md runner/a2ui/shims/*.js)
	cd runner/a2ui && npm run build

runner/a2ui/node_modules/.package-lock.json: runner/a2ui/package-lock.json
	cd runner/a2ui && npm ci

cluster-up:
ifneq ($(KEPT),)
	mkdir -p '$(KEPT)/volumes' '$(KEPT)/secrets' .out
	$(KEPT_MOUNTS) $(KIND_CONFIG) > .out/cluster.yaml
endif
	kind get clusters 2>/dev/null | grep -qx $(CLUSTER) || \
		kind create cluster --name $(CLUSTER) --image $(NODE_IMAGE) --config $(if $(KEPT),.out/cluster.yaml,$(KIND_CONFIG))
ifneq ($(KEPT),)
# kind cannot add a mount to a cluster that was made without DATA.
	docker inspect --format '{{range .Mounts}}{{println .Type .Destination}}{{end}}' $(CLUSTER)-control-plane | \
		grep -qx 'bind /var/local-path-provisioner' || \
		{ echo "The cluster $(CLUSTER) keeps no data, as it was made without DATA: make cluster-down deletes it." >&2; exit 1; }
	$(KUBECTL) replace --force --filename hack/kind/storage-class.yaml
endif
# The nodes pull the images of a mirrored registry from its mirror.
	for mirror in $(NODE_MIRRORS); do \
		registry=$${mirror%%=*}; mirror=$${mirror#*=}; \
		case $$mirror in */*) root=$${mirror%%/*}/v2/$${mirror#*/};; *) root=$$mirror/v2;; esac; \
		for node in $$(kind get nodes --name $(CLUSTER)); do \
			docker exec $$node mkdir -p /etc/containerd/certs.d/$$registry && \
			printf '[host."https://%s"]\n  capabilities = ["pull", "resolve"]\n  override_path = true\n' $$root | \
				docker exec --interactive $$node tee /etc/containerd/certs.d/$$registry/hosts.toml > /dev/null || exit 1; \
		done; \
	done
	$(KUBECTL) create namespace aviary-data --dry-run=client --output yaml | $(KUBECTL) apply -f -

cluster-down:
	kind delete cluster --name $(CLUSTER)

# Prepares the local cluster for Agent Substrate, which the chart installs.
# The nodes answer ARP for the addresses they route, which gVisor needs on
# kind, and a registry holds the harness and runner images. Substrate's own
# PostgreSQL gets the users and schema that the release's setup script
# creates, and SUBSTRATE_VALUES gives the chart their connection strings.
substrate: $(SUBSTRATE_OUT)/source/go.mod
	for node in $$(kind get nodes --name $(CLUSTER)); do \
		docker exec $$node sysctl -q -w net.ipv4.conf.all.proxy_arp=1 || exit 1; \
	done
	$(KUBECTL) apply --filename hack/kind/registry.yaml
	$(call KEPT_SECRET,substrate-postgres)
	$(KUBECTL) get secret substrate-postgres --namespace aviary-data >/dev/null 2>&1 || \
		$(KUBECTL) create secret generic substrate-postgres --namespace aviary-data \
			--from-literal=admin=$$(openssl rand -hex 24) --from-literal=owner=$$(openssl rand -hex 24) \
			--from-literal=readWrite=$$(openssl rand -hex 24)
	$(call KEEP_SECRET,substrate-postgres,aviary-data)
	$(KUBECTL) apply --filename hack/kind/substrate-postgres.yaml
	$(KUBECTL) --namespace aviary-data rollout status statefulset/substrate-postgres --timeout 300s
	$(KUBECTL) --namespace aviary-data exec --stdin substrate-postgres-0 -- sh -c \
		'psql --quiet --no-psqlrc --single-transaction --set=ON_ERROR_STOP=1 --username substrate --dbname substrate \
			--set=substrate_schema=substrate \
			--set=substrate_owner_role=substrate_owner --set=substrate_owner_user=substrate_owner_user \
			--set=substrate_owner_password="$$OWNER_PASSWORD" \
			--set=substrate_readwrite_role=substrate_readwrite --set=substrate_readwrite_user=substrate_readwrite_user \
			--set=substrate_readwrite_password="$$READ_WRITE_PASSWORD"' \
		< $(SUBSTRATE_OUT)/source/pkg/postgressetup/setup.sql
	mkdir -p .out
	(umask 077 && $(KUBECTL) get secret substrate-postgres --namespace aviary-data --output json | \
		jq --from-file hack/kind/substrate-values.jq > $(SUBSTRATE_VALUES))
	$(KUBECTL) --namespace aviary-data rollout status deployment/kind-registry --timeout 300s

# The next four targets install the data layer in the local cluster. Aviary
# needs one database and one event log, for example
# make cluster-up postgres valkey
postgres:
	$(call KEPT_SECRET,postgres-users)
	$(KUBECTL) get secret postgres-users --namespace aviary-data >/dev/null 2>&1 || \
		$(KUBECTL) create secret generic postgres-users --namespace aviary-data \
			--from-literal=aviary=$$(openssl rand -hex 24)
	$(call KEEP_SECRET,postgres-users,aviary-data)
	$(KUBECTL) apply -f hack/kind/postgres.yaml
	$(KUBECTL) --namespace aviary-data rollout status statefulset/postgres --timeout 300s

mysql:
	$(call KEPT_SECRET,mysql-users)
	$(KUBECTL) get secret mysql-users --namespace aviary-data >/dev/null 2>&1 || \
		$(KUBECTL) create secret generic mysql-users --namespace aviary-data \
			--from-literal=root=$$(openssl rand -hex 24) --from-literal=aviary=$$(openssl rand -hex 24)
	$(call KEEP_SECRET,mysql-users,aviary-data)
	$(KUBECTL) apply -f hack/kind/mysql.yaml
	$(KUBECTL) --namespace aviary-data rollout status statefulset/mysql --timeout 300s

valkey:
	$(KUBECTL) get secret valkey-users --namespace aviary-data >/dev/null 2>&1 || \
		$(KUBECTL) create secret generic valkey-users --namespace aviary-data \
			--from-literal=default=$$(openssl rand -hex 24)
	$(KUBECTL) apply -f hack/kind/valkey.yaml
	$(KUBECTL) --namespace aviary-data rollout status deployment/valkey --timeout 300s

redis:
	$(KUBECTL) get secret redis-users --namespace aviary-data >/dev/null 2>&1 || \
		$(KUBECTL) create secret generic redis-users --namespace aviary-data \
			--from-literal=default=$$(openssl rand -hex 24)
	$(KUBECTL) apply -f hack/kind/redis.yaml
	$(KUBECTL) --namespace aviary-data rollout status deployment/redis --timeout 300s

# The next two targets install a secret store in the local cluster, for
# trying projects' secret stores. Aviary itself does not need one.
openbao:
	$(KUBECTL) get secret openbao-root --namespace aviary-data >/dev/null 2>&1 || \
		$(KUBECTL) create secret generic openbao-root --namespace aviary-data \
			--from-literal=token=$$(openssl rand -hex 24)
	$(KUBECTL) apply -f hack/kind/openbao.yaml
	$(KUBECTL) --namespace aviary-data rollout status deployment/openbao --timeout 180s

vault:
	$(KUBECTL) get secret vault-root --namespace aviary-data >/dev/null 2>&1 || \
		$(KUBECTL) create secret generic vault-root --namespace aviary-data \
			--from-literal=token=$$(openssl rand -hex 24)
	$(KUBECTL) apply -f hack/kind/vault.yaml
	$(KUBECTL) --namespace aviary-data rollout status deployment/vault --timeout 180s

# Installs Keycloak in the local cluster, for trying Aviary with
# authentication. Aviary uses it when installed with
# make deploy VALUES=hack/kind/aviary-keycloak-values.yaml
keycloak:
	$(KUBECTL) apply -f hack/kind/keycloak.yaml
	$(KUBECTL) --namespace aviary-data rollout status deployment/keycloak --timeout 300s
	@echo "Keycloak is at http://localhost:8081"

# Installs Headlamp, a web UI for the cluster's resources, logs and events,
# at http://localhost:4466.
headlamp:
	$(KUBECTL) apply -f hack/kind/headlamp.yaml
	$(KUBECTL) --namespace headlamp rollout status deployment/headlamp --timeout 300s
	@echo "Headlamp is at http://localhost:4466"

# Installs Prometheus for the metrics of Aviary and Agent Substrate, Loki and
# Alloy for the logs of the pods in aviary-system, ate-system and
# aviary-runtime, and Grafana with the dashboards in deploy/grafana at
# http://localhost:3000. Each reads its configuration only when it starts, so
# Grafana is restarted, and the others, whose data lasts only as long as their
# pods, are restarted when their ConfigMap changes.
grafana:
	$(KUBECTL) create namespace monitoring --dry-run=client --output yaml | $(KUBECTL) apply -f -
	$(KUBECTL) create configmap grafana-dashboards --namespace monitoring \
		--from-file deploy/grafana/aviary.json --from-file deploy/grafana/substrate.json --dry-run=client --output yaml | \
		$(KUBECTL) apply --server-side -f -
	$(KUBECTL) apply -f hack/kind/prometheus.yaml -f hack/kind/loki.yaml -f hack/kind/alloy.yaml -f hack/kind/grafana.yaml
	for app in prometheus loki alloy; do \
		version=$$($(KUBECTL) --namespace monitoring get configmap $$app --output jsonpath='{.metadata.resourceVersion}') && \
		$(KUBECTL) --namespace monitoring patch deployment $$app --type merge \
			--patch '{"spec": {"template": {"metadata": {"annotations": {"aviary.io/config-version": "'$$version'"}}}}}' || exit 1; \
	done
	$(KUBECTL) --namespace monitoring rollout restart deployment/grafana
	for app in prometheus loki alloy grafana; do \
		$(KUBECTL) --namespace monitoring rollout status deployment/$$app --timeout 300s || exit 1; \
	done
	@echo "Grafana is at http://localhost:3000"

# Builds the web UI and installs it in the local cluster at
# http://localhost:8082, after make deploy. Its server forwards /v1 requests
# to the API. The image ID annotation restarts the pod when the image changes.
web:
	$(BUILD) --file images/web/Dockerfile --tag $(WEB_IMAGE) .
	kind load docker-image --name $(CLUSTER) $(WEB_IMAGE)
	$(KUBECTL) apply --filename hack/kind/web.yaml
	image=$$(docker image inspect --format '{{.Id}}' $(WEB_IMAGE)) && \
	$(KUBECTL) --namespace aviary-system patch deployment aviary-web --type merge \
		--patch '{"spec": {"template": {"metadata": {"annotations": {"aviary.io/image-id": "'$$image'"}}}}}'
	$(KUBECTL) --namespace aviary-system rollout status deployment/aviary-web --timeout 120s
	@echo "The web UI is at http://localhost:8082"

# Serves the web UI from web/ at http://localhost:5173, reloading it when a
# file is saved. Without API it runs on example data in the browser; API
# names an API to use instead, such as the local cluster's:
# make web-dev API=http://localhost:8080
# If the API authenticates callers, set the OpenID Connect issuer and client
# in the environment, for example those of make keycloak:
# AVIARY_OIDC_ISSUER=http://keycloak.localhost:8081/realms/aviary \
# AVIARY_OIDC_CLIENT_ID=aviary make web-dev API=http://localhost:8080
web-dev: web/node_modules/.package-lock.json
	cd web && $(if $(API),AVIARY_API=$(API) )npm run dev

# Builds the documentation into docs/dist as a static site. The build fails
# on a link between pages that leads nowhere.
docs: docs/node_modules/.package-lock.json
	cd docs && ASTRO_TELEMETRY_DISABLED=1 npm run build

# Serves the documentation from docs/ at http://localhost:4321, reloading a
# page when its file is saved.
docs-dev: docs/node_modules/.package-lock.json
	cd docs && ASTRO_TELEMETRY_DISABLED=1 npm run dev

build: $(SUBSTRATE_OUT)/source/go.mod
	$(BUILD) --file images/supervisor/Dockerfile --tag $(SUPERVISOR_IMAGE) .
	$(BUILD) --file images/runner/Dockerfile --tag $(RUNNER_IMAGE) .
	$(BUILD) --tag $(HARNESS_BASE_IMAGE) images/harness-base
	$(BUILD) --tag $(OPENCODE_IMAGE) images/harness-opencode
	$(BUILD) --tag $(CODEX_IMAGE) images/harness-codex
	$(BUILD) --tag $(CLAUDE_CODE_IMAGE) images/harness-claude-code
	$(BUILD) --file images/mock-llm/Dockerfile --tag $(MOCK_LLM_IMAGE) .
	$(BUILD) --file images/substrate-keys/Dockerfile --tag $(SUBSTRATE_KEYS_IMAGE) $(SUBSTRATE_OUT)/source

# Loads the images into the cluster's nodes, and pushes the harness and
# runner images from a node into the cluster's registry, where Substrate
# pulls them by digest as localhost:5001. HARNESS_VALUES names them for the
# chart.
images: build
	kind load docker-image --name $(CLUSTER) $(SUPERVISOR_IMAGE) $(MOCK_LLM_IMAGE) $(SUBSTRATE_KEYS_IMAGE)
	kind load docker-image --name $(CLUSTER) --nodes $(CLUSTER)-control-plane $(OPENCODE_IMAGE) $(CODEX_IMAGE) $(CLAUDE_CODE_IMAGE) $(RUNNER_IMAGE)
	mkdir -p .out
	registry=$$($(KUBECTL) --namespace aviary-data get service kind-registry --output jsonpath='{.spec.clusterIP}'):5000 && \
	ctr="docker exec $(CLUSTER)-control-plane ctr --namespace k8s.io" && \
	printf 'runtime:\n  harnesses:\n' > $(HARNESS_VALUES).new && \
	for image in $(OPENCODE_IMAGE) $(CODEX_IMAGE) $(CLAUDE_CODE_IMAGE) $(RUNNER_IMAGE); do \
		$$ctr images tag --force docker.io/library/$$image $$registry/$$image > /dev/null && \
		$$ctr images push --plain-http $$registry/$$image > /dev/null && \
		digest=$$($$ctr images ls name==$$registry/$$image | awk 'NR == 2 { print $$3 }') && \
		[ -n "$$digest" ] && \
		name=$${image%:dev} && \
		case $$name in \
			aviary-harness-*) printf '    %s:\n      image: localhost:5001/%s@%s\n' $${name#aviary-harness-} $$name $$digest ;; \
			*) printf '  runner:\n    image: localhost:5001/%s@%s\n' $$name $$digest ;; \
		esac >> $(HARNESS_VALUES).new || exit 1; \
	done
	mv $(HARNESS_VALUES).new $(HARNESS_VALUES)

# Creates the Secrets the chart reads, with the URLs of the cluster's
# database and event log, and fails unless it has exactly one of each. The
# encryption key is created only once: secrets encrypted with it cannot be
# decrypted with another.
secrets:
	@installed() { $(KUBECTL) get secret "$$@" --namespace aviary-data --ignore-not-found --output name | wc -l; }; \
	databases=$$(installed postgres-users mysql-users) && [ "$$databases" -eq 1 ] || \
		{ echo "The cluster has $$databases databases, and Aviary needs one: make postgres or make mysql installs one." >&2; exit 1; }; \
	logs=$$(installed valkey-users redis-users) && [ "$$logs" -eq 1 ] || \
		{ echo "The cluster has $$logs event logs, and Aviary needs one: make valkey or make redis installs one." >&2; exit 1; }
	$(KUBECTL) create namespace aviary-system --dry-run=client --output yaml | $(KUBECTL) apply -f -
	$(KUBECTL) label namespace aviary-system ate.dev/api-access=true --overwrite
	if $(KUBECTL) get secret mysql-users --namespace aviary-data >/dev/null 2>&1; then \
		$(KUBECTL) get secret mysql-users --namespace aviary-data --output json | \
			jq '{apiVersion, kind, type, metadata: {name: "aviary-database"}, stringData: {uri: ("mysql://aviary:" + (.data.aviary | @base64d) + "@mysql.aviary-data:3306/aviary")}}'; \
	else \
		$(KUBECTL) get secret postgres-users --namespace aviary-data --output json | \
			jq '{apiVersion, kind, type, metadata: {name: "aviary-database"}, stringData: {uri: ("postgresql://aviary:" + (.data.aviary | @base64d) + "@postgres.aviary-data:5432/aviary")}}'; \
	fi | $(KUBECTL) apply --namespace aviary-system -f -
	if $(KUBECTL) get secret redis-users --namespace aviary-data >/dev/null 2>&1; then \
		$(KUBECTL) get secret redis-users --namespace aviary-data --output json | \
			jq '{apiVersion, kind, type, metadata: {name: "aviary-events"}, stringData: {uri: ("redis://default:" + (.data.default | @base64d) + "@redis.aviary-data:6379")}}'; \
	else \
		$(KUBECTL) get secret valkey-users --namespace aviary-data --output json | \
			jq '{apiVersion, kind, type, metadata: {name: "aviary-events"}, stringData: {uri: ("valkey://default:" + (.data.default | @base64d) + "@valkey.aviary-data:6379")}}'; \
	fi | $(KUBECTL) apply --namespace aviary-system -f -
	$(call KEPT_SECRET,aviary-encryption)
	$(KUBECTL) get secret aviary-encryption --namespace aviary-system >/dev/null 2>&1 || \
		$(KUBECTL) create secret generic aviary-encryption --namespace aviary-system \
			--from-literal=k1=$$(openssl rand -base64 32)
	$(call KEEP_SECRET,aviary-encryption,aviary-system)

# Installs Aviary with Agent Substrate, after make substrate and make images,
# and runs make gvisor. The image ID annotation restarts the pods that run
# the Supervisor image when the image changes. The Service host.aviary-system
# has the address Docker gives containers for their host, and
# hack/kind/aviary-values.yaml makes it the sandboxes' localhost, so a model
# provider at localhost reaches a model server on this machine. VALUES adds
# values files, for example
# make deploy VALUES=my-values.yaml
deploy: secrets $(SUBSTRATE_CHART)
	host=$$(docker run --rm --add-host host:host-gateway --entrypoint getent $(NODE_IMAGE) ahostsv4 host | head -n 1 | cut -d ' ' -f 1) && \
	[ -n "$$host" ] && \
	printf 'apiVersion: v1\nkind: Service\nmetadata: {name: host, namespace: aviary-system}\nspec: {clusterIP: None}\n---\napiVersion: discovery.k8s.io/v1\nkind: EndpointSlice\nmetadata:\n  name: host\n  namespace: aviary-system\n  labels: {kubernetes.io/service-name: host}\naddressType: IPv4\nendpoints:\n  - addresses: ["%s"]\n' "$$host" | \
		$(KUBECTL) apply -f -
	image=$$(docker image inspect --format '{{.Id}}' $(SUPERVISOR_IMAGE)) && \
	$(HELM) upgrade --install aviary deploy/charts/aviary \
		--namespace aviary-system \
		--values hack/kind/aviary-values.yaml --values $(SUBSTRATE_VALUES) --values $(HARNESS_VALUES) \
		--set-string 'supervisor.podAnnotations.aviary\.io/image-id='$$image \
		--set-string 'stateMetrics.podAnnotations.aviary\.io/image-id='$$image \
		$(addprefix --values ,$(VALUES)) \
		--wait --timeout 10m
	$(KUBECTL) apply --filename hack/kind/api.yaml
	$(MAKE) gvisor
	@echo "The API is at http://localhost:8080"

# Copies the gVisor releases that the cluster's SandboxConfig locates in the
# chart's store, for the nodes' architectures, from the same paths under
# STORAGE_GOOGLEAPIS_COM. atelet downloads them from the store, and tries
# again after a failed download. Each release is downloaded once into
# .out/gvisor and verified against its sha256. The upload runs on a store
# pod's node: the store's network policy admits only the pods that use the
# store, but a node always reaches its own pods.
gvisor:
	mkdir -p .out/gvisor
	config=$$($(KUBECTL) get sandboxconfig gvisor-default --output json) && \
	archs=$$($(KUBECTL) get nodes --output json | jq -c '[.items[].status.nodeInfo.architecture] | unique') && \
	releases=$$(printf '%s\n' "$$config" | \
		jq -r --argjson archs "$$archs" '.spec.versions[].assets | to_entries[] | select(.key | IN($$archs[])) | .value.gvisor | select(.url | startswith("s3://aviary/")) | .url + "@" + .sha256') || exit 1; \
	[ -n "$$releases" ] || exit 0; \
	store=$$($(KUBECTL) --namespace aviary-system get pods --selector app.kubernetes.io/name=substrate-store \
		--field-selector status.phase=Running --output jsonpath='{.items[0].spec.nodeName} {.items[0].status.podIP}') && \
	[ -n "$$store" ] || { echo "The cluster has no store of the chart to copy the releases of gVisor into." >&2; exit 1; }; \
	node=$${store% *} && ip=$${store#* } && \
	user=$$($(KUBECTL) --namespace aviary-system get secret substrate-store --output json | \
		jq -r '(.data.accessKeyId | @base64d) + ":" + (.data.secretAccessKey | @base64d)') && \
	for release in $$releases; do \
		url=$${release%@*} && sum=$${release##*@} && name=$${url#s3://aviary/} && \
		file=.out/gvisor/$$sum; \
		if [ ! -e $$file ]; then \
			curl --fail --silent --show-error --location --output $$file.$$$$ $(STORAGE_GOOGLEAPIS_COM)/$$name || \
				{ rm -f $$file.$$$$; exit 1; }; \
			openssl dgst -sha256 -r $$file.$$$$ | grep -q "^$$sum " || \
				{ rm -f $$file.$$$$; echo "The checksum of $(STORAGE_GOOGLEAPIS_COM)/$$name is not $$sum." >&2; exit 1; }; \
			mv $$file.$$$$ $$file; \
		fi; \
		docker exec --interactive $$node sh -c 'cat > /tmp/gvisor.tar.zstd' < $$file && \
		docker exec $$node curl --fail --silent --show-error --aws-sigv4 aws:amz:us-east-1:s3 --user "$$user" \
			--upload-file /tmp/gvisor.tar.zstd http://$$ip:7070/aviary/$$name && \
		docker exec $$node rm /tmp/gvisor.tar.zstd || exit 1; \
	done

# Runs the e2e in a new cluster of its own, in two parts. Every test that
# needs no identity provider runs on the installation from e2e-up. Then
# e2e-move moves it to MySQL, Redis and Keycloak, installed while the first
# part runs, and the tests that depend most on the database, the event log
# and the identity provider run.
# The cluster is deleted if the tests pass. After a failure it is kept, with
# its logs and kubeconfig in .out/e2e/<cluster>:
# KUBECONFIG=.out/e2e/aviary-e2e/host.kubeconfig kubectl get pods --all-namespaces
# make e2e-run reruns the tests of the current part, and make e2e-down
# deletes the cluster.
e2e: e2e-up
	$(MAKE) -j2 e2e-run mysql redis keycloak
	$(MAKE) e2e-move
	$(MAKE) e2e-run
	$(MAKE) e2e-down

# The chart's values in the e2e cluster.
E2E_VALUES = --values test/e2e/values.yaml --values $(SUBSTRATE_VALUES) --values $(HARNESS_VALUES)

# Installs Aviary in a new cluster for the e2e, on PostgreSQL and Valkey,
# with the mock model server and OpenBao.
e2e-up: $(SUBSTRATE_CHART)
	$(MAKE) cluster-down cluster-up postgres valkey CLUSTER=$(CLUSTER) KIND_CONFIG=$(KIND_CONFIG) DATA=
	$(MAKE) substrate openbao images secrets CLUSTER=$(CLUSTER) DATA=
	$(KUBECTL) apply --filename test/e2e/mock-llm.yaml --filename hack/kind/api.yaml
	$(HELM) upgrade --install aviary deploy/charts/aviary --namespace aviary-system $(E2E_VALUES) --wait --timeout 10m
	$(MAKE) gvisor CLUSTER=$(CLUSTER) DATA=
	$(KUBECTL) --namespace aviary-e2e rollout status deployment/mock-llm --timeout 120s

# Moves the e2e installation to MySQL, Redis and Keycloak, installing any that
# the cluster lacks: it deletes PostgreSQL and Valkey, points the Secrets at
# MySQL and Redis, and upgrades the chart with Keycloak; the upgrade migrates
# MySQL. The annotations restart the pods that read the Secrets.
e2e-move: $(SUBSTRATE_CHART)
	$(MAKE) mysql redis keycloak CLUSTER=$(CLUSTER) DATA=
	$(KUBECTL) delete --filename hack/kind/postgres.yaml --filename hack/kind/valkey.yaml --ignore-not-found
	$(KUBECTL) delete secret postgres-users valkey-users --namespace aviary-data --ignore-not-found
	$(MAKE) secrets CLUSTER=$(CLUSTER) DATA=
	$(HELM) upgrade aviary deploy/charts/aviary --namespace aviary-system $(E2E_VALUES) \
		--values hack/kind/aviary-keycloak-values.yaml \
		--set-string 'supervisor.podAnnotations.aviary\.io/database=mysql' \
		--set-string 'stateMetrics.podAnnotations.aviary\.io/database=mysql' \
		--wait --timeout 10m

# The tests run on the kind network and reach the API at the node port that
# hack/kind/api.yaml opens. They are the current part's tests: TestAviary, or
# TestMoved once e2e-move has run. The moved installation authenticates
# requests, and the tests sign in.
e2e-run:
	mkdir -p $(E2E_OUT)
	kind get kubeconfig --internal --name $(CLUSTER) > $(E2E_OUT)/kubeconfig
	auth=$$($(HELM) get values aviary --namespace aviary-system --output json | jq --compact-output '.supervisor.auth.provider // empty') && \
	tests=TestAviary && { [ -z "$$auth" ] || tests=TestMoved; } && \
	$(call GO,test,--network kind --env AVIARY_E2E_KUBECONFIG=/src/$(E2E_OUT)/kubeconfig \
		--env AVIARY_E2E_API=http://$(CLUSTER)-control-plane:30080 \
		--env AVIARY_E2E_IDENTITY=$${auth:+keycloak} \
		--env AVIARY_E2E_HARNESSES="$(E2E_HARNESSES)") test -count=1 -timeout 20m -v ./e2e/... -run "^$$tests\$$" $(TESTS); \
		status=$$?; [ $$status = 0 ] || { \
			for part in supervisor state-metrics; do \
				$(KUBECTL) --namespace aviary-system logs --selector app.kubernetes.io/component=$$part \
					--prefix --tail -1 > $(E2E_OUT)/$$part.log 2>&1; \
			done; \
			for part in ate-api-server atenet-router atenet-egress; do \
				$(KUBECTL) --namespace ate-system logs deployment/$$part --all-containers --prefix --tail -1 \
					> $(E2E_OUT)/$$part.log 2>&1; \
			done; \
			$(KUBECTL) --namespace ate-system logs daemonset/atelet --all-containers --prefix --tail -1 > $(E2E_OUT)/atelet.log 2>&1; \
			$(KUBECTL) --namespace aviary-runtime logs --selector ate.dev/worker-pool --prefix --tail -1 > $(E2E_OUT)/workers.log 2>&1; \
			$(KUBECTL) get pods,workerpools.ate.dev --all-namespaces --output wide > $(E2E_OUT)/pods.txt 2>&1; \
			$(KUBECTL) get events --all-namespaces --sort-by .lastTimestamp > $(E2E_OUT)/events.txt 2>&1; \
			echo "e2e failed: the cluster $(CLUSTER) is kept, and its logs are in $(E2E_OUT)"; \
		}; exit $$status

e2e-down: cluster-down
	rm -f $(E2E_KUBECONFIG) $(E2E_OUT)/kubeconfig
