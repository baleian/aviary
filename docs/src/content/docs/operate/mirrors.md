---
title: Mirrors
description: How to build and run Aviary in a network that does not reach the public registries.
---

`make` downloads images and packages from public registries, and the
releases of Agent Substrate and gVisor from their projects, when it builds
the images, runs the tests and creates the local cluster. If your network
does not reach them, name their mirrors in the environment, on the `make`
command line, or in `.env`: a file at the root of the repository that Git
ignores, with `NAME=value` lines without quotes.

| Variable | Mirror of |
| --- | --- |
| `DOCKER_IO`, `GCR_IO`, `GHCR_IO`, `QUAY_IO`, `REGISTRY_K8S_IO` | The registry of that name. The value is a registry, with a path if the mirror has one, such as `mirror.example.com/docker-hub`. The nodes of the local cluster also pull the images of these registries from the mirrors, over HTTPS. |
| `GOPROXY` | The Go module proxy. Go's own variable. |
| `NPM_CONFIG_REGISTRY` | The npm registry. npm's own variable. |
| `CRATES_IO` | crates.io. The value is a registry as Cargo names one, such as `sparse+https://mirror.example.com/crates/index/`. |
| `DEB_DEBIAN_ORG` | `http://deb.debian.org`, for the Debian packages of the harness images. The value is an address that serves `debian` and `debian-security`, such as `https://mirror.example.com/deb`. The images keep it as their package source. |
| `SUBSTRATE_REPO` | The Agent Substrate repository, `https://github.com/agent-substrate/substrate`, for the source of its release, from whose manifests `make chart` builds Substrate's chart. |
| `STORAGE_GOOGLEAPIS_COM` | `https://storage.googleapis.com`, for the [gVisor releases](#the-releases-of-gvisor) that the sandboxes run in. The value is an address that serves the bucket `gvisor`, such as `https://mirror.example.com/gcs`. `make deploy` copies the releases into the local cluster's store, from which atelet downloads them. |

Most images are pulled by digests that the repository pins, so a mirror must
serve its registry's images unchanged. The builds reach the package mirrors,
and the nodes the registry mirrors, without credentials, and both trust the
certificate authorities that their images include. rustup takes the Rust
toolchain from the server in its own variable, `RUSTUP_DIST_SERVER`.

The nodes of the local cluster pull Substrate's images from `ghcr.io` or its
mirror. Substrate's workers pull the images of a sandbox themselves, without
the nodes' mirrors, so the local cluster keeps the harness images and the
runner image in a registry of its own. In a cluster of your own,
`substrate.images.registry` names a mirror of Substrate's images, and
[Images](./installation.md#images) lists every image that the chart values
name.

## The releases of gVisor

atelet, Substrate's agent on each node, downloads the gVisor releases that
the sandboxes run in, and checks them against the sha256 sums that the chart
pins. By default it downloads them from the public bucket `gs://gvisor`, and
in the local cluster from the chart's store. If your cluster does not reach
the bucket, copy the releases to the object storage, each at the path that
it has under `gs://gvisor`, and set their location in
`substrate.gvisor.location`, such as `s3://my-bucket/gvisor`. atelet reads
them there with its access to the object storage, and the workers on its
node start once it has them. With the chart's store, the location can be
`s3://aviary/gvisor`: copy the releases there through
`kubectl port-forward service/substrate-store 7070` in the release
namespace, with the access key in the Secret `substrate-store`.

The chart's SandboxConfig names the releases, one for each architecture of
each version. The release at `gs://gvisor/<path>` is also at
`https://storage.googleapis.com/gvisor/<path>`. To list them:

```sh
kubectl get sandboxconfig gvisor-default --output jsonpath='{..url}'
```
