# network-operator
<p align='center'>
    <img alt="Kubernetes" src="https://img.shields.io/badge/kubernetes-326ce5.svg?&style=for-the-badge&logo=kubernetes&logoColor=white">
</p>

With our BGP-EVPN to the host architecture, `network-operator` is responsible for the configuration and monitoring of the host router according to the specified declarative state.

## Documentation

User documentation (concepts, installation, and task guides for Inbound,
Outbound, Layer2Attachment, BGPPeering, PodNetwork and Traffic Mirroring) lives
under [`docs/`](docs/index.md) and is published as a versioned site with
MkDocs Material. Build it locally with `make docs-serve`; regenerate the
auto-generated CRD reference with `make docs-api`.

The project provides five components:
- One central `operator`, taking in desired state and deriving config revisions out of it. Further it controls the gradual rollout of the revisions.
  This is achieved by generating the `NodeNetworkConfig` and `NodeNetplanConfig` resources for each node, waiting for them to be provisioned successfully and then choosing the next node.
- A set of "agents" running as DaemonSets:
  - `agent-cra-frr`: Reading the `NodeNetworkConfig` for the respective node it is running on.
    It is responsible for configuring the so called _Containerized Routing Agent_ (CRA) of FRR.
  - `agent-cra-vsr`: Reading the `NodeNetworkConfig` for the respective node it is running on.
    It is responsible for configuring the so called _Containerized Routing Agent_ (CRA) of vSR.
  - `agent-netplan`: Taking the `NodeNetplanConfig` and applying it to the host network namespace.
  - `agent-hbn-l2`: This is an alternative to `agent-netplan`, providing a very simple binary to apply the needed configuration, a subset of the `netplan` functionality and spec.
- The _containerized routing agent_ (CRA), providing FRR and a small `cra-frr` configuration binary. This exposes an API to dynamically configure L2 and L3VNIs and reconfigure FRR.
- 6WIND vSR is not part of this repository but can be obtained through https://www.6wind.com

## Node readiness signalling

During initialisation nodes may be tainted to prevent premature workload scheduling while the network stack is being prepared. The taints to be removed are configurable via the healthcheck configuration file (`/opt/network-operator/net-healthcheck-config.yaml`) using the `taints` field:

```yaml
taints:
  - node.cloudprovider.kubernetes.io/uninitialized
  - node.t-caas.telekom.com/uninitialized
```

Once all health checks (interface state, reachability targets, API server access) pass, these configured taints are removed and a custom Node condition is created or updated:

```text
Type:    NetworkOperatorReady
Status:  True | False
Reason:  <see below>
Message: Human readable description of the last evaluation.
```

Common reasons:
- `HealthChecksPassed` – all checks succeeded
- `InterfaceCheckFailed` – one or more configured interfaces are not UP (supports glob patterns like `eth*`, `bond?`)
- `ReachabilityCheckFailed` – a configured reachability target is unreachable
- `APIServerCheckFailed` – cannot reach the Kubernetes API server

Agent-specific reasons:
- `NetplanInitializationFailed` / `NetplanApplyFailed` – netplan agent errors
- `VLANReconcileFailed` / `LoopbackReconcileFailed` – hbn-l2 agent errors
- `ConfigFetchFailed` – failed to fetch node configuration

This allows cluster operators and higher level automation to rely on a standard Node condition instead of only watching for taint removal. When any health check fails the condition is set to `False` with the corresponding reason; taints are not re-applied (to avoid disruptive rescheduling) but the condition provides ongoing status.

Configuration can also be split across multiple files using external sources (`interfacesFile`, `reachabilityFile`, `taintsFile`). This is useful for reading parts of the configuration from hostPath mounts or ConfigMaps. Missing files are silently ignored, enabling graceful fallback with `FileOrCreate` volume strategies.

A sample healthcheck configuration file is provided at [config/samples/net-healthcheck-config.yaml](config/samples/net-healthcheck-config.yaml).

## Prometheus metrics

The network operator exposes Prometheus metrics for observability. See [docs/reference/metrics.md](docs/reference/metrics.md) for the complete list of metrics.

![schematic diagram of CRA and the host ns](./docs/assets/cra-architecture.png)

## Deploying the operator
There are two possibilities to deploy the operator:
1. Run everything through Kubernetes, providing BGP-EVPN services to an existing cluster
2. Start `cra-frr` as a standalone container during provisioning and deploy the other components later with Kubernetes.

```
WIP
```

## Go API module

The CRD Go types under `api/` are a separate module, so consumers don't inherit the operator's dependencies:

```sh
go get github.com/telekom/das-schiff-network-operator/api@vX.Y.Z
```

Each release tag `vX.Y.Z` is mirrored to `api/vX.Y.Z` by CI, starting with the first release that contains the module (until then, use `@main`). When you switch to it, upgrade or drop any requirement on the root module `github.com/telekom/das-schiff-network-operator` at a version that still contains `api/`, otherwise Go reports an ambiguous import. While your `go.mod` requires such a root version, `go mod tidy` keeps resolving the api packages from it, with all of its dependencies, so add the api module explicitly with `go get`.

The root module `github.com/telekom/das-schiff-network-operator` is only consumable at release tags. Between releases its `go.mod` requires the api module at the last released version (or `v0.0.0` before the first one) and builds against `./api` through a `replace`, which Go ignores in dependencies, so a pseudo-version such as `@main` of the root module fails to resolve or compiles against an older api module.

Maintainers:

- `api/go.mod` declares the minimum versions the API types need and is maintained by hand. Dependabot only updates the root module, so run `go -C api mod tidy` after changing `api/`.
- Inside this repository the root module uses the api module through `replace … => ./api`. Before tagging `vX.Y.Z`, pin the requirement to the release: `go mod edit -require=github.com/telekom/das-schiff-network-operator/api@vX.Y.Z`. The release workflow (`draft_release.yaml`) fails unless `go.mod` requires the api module at the pushed tag (`make verify-api-require RELEASE_TAG=vX.Y.Z`). It then creates `api/vX.Y.Z` on the same commit, and only after that publishes the draft release, the images and the versioned docs (`docs-release.yaml`).
  - This applies to every `v*` tag, pre-releases (`-alpha`, `-beta`, `-rc`, …) included.
  - The "Release Tags" ruleset protects every tag except `v*-alpha*`, `v*-beta*` and `v*-test*` against deletion and moves, with no bypass. That includes the `api/` twin of a pre-release tag. A pre-release tag can therefore no longer be re-pushed to another commit: its `api/` tag stays on the old commit, and the tag job fails on the SHA mismatch. Bump the suffix instead (`-alpha.2` instead of moving `-alpha.1`).
  - A release tag pushed without the pin publishes nothing, but because the tag is protected, that version number is burned. Pin, then tag the next patch version.

## E2E CNI bootstrap

Both E2E clusters wait for the Multus DaemonSet rollout before continuing.
The daemon's readiness probe requires its host-side `00-multus.conf` and Unix
socket to exist, preventing annotated pods from starting with Calico alone
while Multus is still installing.

Cluster-2 gateway readiness probes also verify the secondary IPv4/IPv6
addresses and routes, so a merely `Running` gateway cannot conceal a missing
network attachment. Installation and readiness failures stop setup rather
than allowing cascading connectivity failures in the test suites.
`MULTUS_VERSION` selects the upstream manifest version (default: `v4.1.4`).

## License

This project is licensed under Apache License Version 2.0.

Copyright (c) 2022-2025 Deutsche Telekom AG.

Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file except in compliance with the License.

You may obtain a copy of the License at https://www.apache.org/licenses/LICENSE-2.0.

Unless required by applicable law or agreed to in writing, software distributed under the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied. See the LICENSE for the specific language governing permissions and limitations under the License.
