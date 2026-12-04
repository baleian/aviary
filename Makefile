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
export DOCKER_IO

GO_IMAGE := $(DOCKER_IO)/library/golang:1.27.4-trixie@sha256:b54b2639de8c1bfe538ec5ffc45f29b1932235ac5f6d63c059853646677112d9
SQLC_IMAGE := $(DOCKER_IO)/sqlc/sqlc:1.31.1@sha256:70f53171d27b2424e9358869975455a6e955a5aa8e58a998a270a6e34e525537

# The directories of the Go module that hold packages.
GO_DIRS := api supervisor
GO_PACKAGES := $(addprefix ./,$(addsuffix /...,$(GO_DIRS)))
# Runs Go in a container, so the host needs no Go toolchain. The argument is
# extra docker options. The aviary-go volume caches modules and builds, and
# GOPROXY is passed on from the environment.
IN_GO = docker run --rm --user $$(id -u):$$(id -g) --env HOME=/tmp --env GOCACHE=/go/cache --env GOPROXY \
	--volume aviary-go:/go --volume $(CURDIR):/src --workdir /src $(1) $(GO_IMAGE)
GO = $(call IN_GO,$(1)) go
GO_TEST := test -race -shuffle=on -count=1 -timeout 2m
SQLC := docker run --rm --user $$(id -u):$$(id -g) \
	--volume $(CURDIR)/supervisor:/src --workdir /src $(SQLC_IMAGE)
# A number for this checkout. The services that its tests start are named
# with it, so that checkouts on one machine can run their tests at the same
# time.
CHECKOUT := $(shell pwd -P | cksum | cut -d ' ' -f 1)
SERVICES := docker compose --file test/compose.yaml --project-name aviary-test-supervisor-$(CHECKOUT)
IN_SERVICES := --network aviary-test-supervisor-$(CHECKOUT)_default \
	--env AVIARY_TEST_POSTGRES_URL=postgres://postgres:test@database:5432/postgres \
	--env AVIARY_TEST_VALKEY_URL=valkey://default:test@events-valkey:6379 \
	--env AVIARY_TEST_REDIS_URL=redis://default:test@events-redis:6379

.PHONY: sqlc lint test test-supervisor

# Generates the Go code of the SQL queries. Run it after changing a query or
# a migration.
sqlc:
	$(SQLC) generate

# Checks formatting, runs the linters, and checks that the generated code is
# up to date.
lint:
	@files=$$($(call IN_GO) gofmt -l $(GO_DIRS)) || exit 1; \
		[ -z "$$files" ] || { echo "gofmt would change these files:"; echo "$$files"; exit 1; }
	$(call GO) vet $(GO_PACKAGES)
	$(SQLC) diff

# Runs the tests that need no cluster, in parallel. TESTS narrows a single
# target, for example
# make test-supervisor TESTS='-run TestTurns ./supervisor/internal/store'
test:
	$(MAKE) --jobs $(if $(filter output-sync,$(.FEATURES)),--output-sync=target) test-supervisor

test-supervisor: TESTS ?= ./supervisor/...
test-supervisor:
	$(SERVICES) up --detach --wait --force-recreate
	$(call GO,$(IN_SERVICES)) $(GO_TEST) $(TESTS); \
		status=$$?; $(SERVICES) down --volumes; exit $$status
