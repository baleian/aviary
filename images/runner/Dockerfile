ARG DOCKER_IO=docker.io

# The A2UI agent SDK, bundled for the QuickJS of the runner, and the skill
# that it writes from the catalog of agents.
FROM ${DOCKER_IO}/library/node:26.13.1-trixie-slim@sha256:e6bedef217677b276c591795e169840edd9096dbf13f29df8ef8d1856b8820bc AS sdk
ARG NPM_CONFIG_REGISTRY
WORKDIR /src/runner/a2ui
COPY runner/a2ui/package.json runner/a2ui/package-lock.json runner/a2ui/.npmrc ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY runner/a2ui/entry.js runner/a2ui/skill.js runner/a2ui/aviary.md ./
COPY runner/a2ui/shims shims
COPY web/src/a2ui/agent-catalogs.json /src/web/src/a2ui/agent-catalogs.json
RUN npm run build

FROM ${DOCKER_IO}/library/rust:1.99.1-alpine3.24@sha256:44819b27be4c97b0e4d7203bd2e02c4820f97700211b6a37fb4c246a2de59383 AS build
ENV RUSTUP_AUTO_INSTALL=0
# A registry that replaces crates.io, if set.
ARG CRATES_IO
RUN [ -z "$CRATES_IO" ] || cat > "$CARGO_HOME/config.toml" <<EOF
[source.crates-io]
replace-with = "mirror"
[source.mirror]
registry = "$CRATES_IO"
EOF
WORKDIR /src
COPY rust-toolchain.toml Cargo.toml Cargo.lock ./
COPY runner runner
COPY --from=sdk /src/runner/a2ui/dist runner/a2ui/dist
# The catalogs that the runner checks what agents draw against.
COPY web/src/a2ui/agent-catalogs.json web/src/a2ui/agent-catalogs.json
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/src/target \
    cargo build --release --locked --package aviary-runner && \
    cp target/release/aviary-runner /aviary-runner

FROM scratch
COPY --from=build /aviary-runner /aviary-runner
