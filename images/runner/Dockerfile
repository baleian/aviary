ARG DOCKER_IO=docker.io

# The A2UI agent SDK, bundled for the runner's QuickJS, and the skill that it
# writes from the agents' catalog.
FROM ${DOCKER_IO}/library/node:26.13.1-trixie-slim@sha256:e6bedef217677b276c591795e169840edd9096dbf13f29df8ef8d1856b8820bc AS a2ui
ARG NPM_CONFIG_REGISTRY
WORKDIR /src/a2ui
COPY a2ui/package.json a2ui/package-lock.json a2ui/.npmrc ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY a2ui ./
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
# The build context is the runner's crate.
WORKDIR /src
COPY . .
COPY --from=a2ui /src/a2ui/dist a2ui/dist
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/src/target \
    cargo build --release --locked && \
    cp target/release/aviary-runner /aviary-runner

# Bubblewrap, which confines the commands that people run in the sandbox,
# built statically from Debian's source package, so that it runs in any
# harness image.
FROM ${DOCKER_IO}/library/golang:1.27.4-trixie@sha256:b54b2639de8c1bfe538ec5ffc45f29b1932235ac5f6d63c059853646677112d9 AS bwrap
# DEB_DEBIAN_ORG replaces the Debian archive with a mirror.
ARG DEB_DEBIAN_ORG=http://deb.debian.org
RUN sed --in-place -e "s|http://deb.debian.org|$DEB_DEBIAN_ORG|" -e "s|^Types: deb$|Types: deb deb-src|" \
        /etc/apt/sources.list.d/debian.sources && \
    apt-get update && \
    apt-get install --yes --no-install-recommends meson ninja-build pkgconf libcap-dev dpkg-dev && \
    cd /tmp && apt-get source bubblewrap && cd bubblewrap-*/ && \
    meson setup build --prefer-static -Dc_link_args=-static -Dstrip=true -Dselinux=disabled -Dman=disabled \
        -Dtests=false -Dbash_completion=disabled -Dzsh_completion=disabled && \
    ninja -C build bwrap && \
    cp build/bwrap /bwrap

FROM scratch
COPY --from=build /aviary-runner /aviary-runner
COPY --from=bwrap /bwrap /bwrap
