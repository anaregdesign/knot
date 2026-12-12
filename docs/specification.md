# Knot specification

Knot is a general-purpose, highly available key-value store in the same family as Hitch. Hitch replicates shards with Raft; Knot has neither a fixed leader nor sharding. Each replica holds the full data set across all Keyspaces. Full replication does not require every replica to acknowledge an operation before it can succeed.

The [glossary](glossary.md) governs vocabulary in the API, code, and documentation. The [detailed design](detailed-design.md) maps the v0 requirements to Store transitions, checked proofs, and implementation acceptance tests. The [design decisions](design.md) summarize the quorum and storage assumptions.

## Data and operations

- A Keyspace is a logical namespace selected by a caller-provided string. The identity of a key is the pair `(Keyspace, key)`. Identical key bytes in different Keyspaces refer to independent records, so multiple applications can share a cluster. Knot does not inherit Hitch's numeric Keyspace IDs or assume its authorization rules.
- Logical keys and values are opaque bytes (`[]byte` in Go, `bytes` in Protobuf). Knot does not interpret their contents or implement application business logic.
- A read returns the current value or confirmed absence. A Put replaces the value; a Delete makes the key absent. An empty value is not a deletion. A Delete takes its place in the key's order even if the key was already absent. These are behavioral terms, not final RPC names.
- The v0 contract accepts nonempty UTF-8 Keyspaces of up to 255 bytes, opaque keys of up to 64 KiB, and values of up to 1 MiB. Empty keys and empty values are allowed. Complete RPC messages are bounded at 2 MiB, not just their payloads. If the next order tag cannot be represented, reject the mutation without wrapping, resetting, or reusing a tag.

The SDK enforces the value limit on a decoded Read response as well as on a Put request. A present arm that exceeds the value limit is an error, even if the complete message fits; it is not absence or a reason to fail over the read.

## Consistency and failure

Reads, writes, and deletes on the same `(Keyspace, key)` are **linearizable**, regardless of the replica the client contacts. When a client observes success before the next operation begins, their order must reflect that real-time order. Concurrent operations must admit one legal order: a read returns the state after the last preceding mutation in that order. A mutation with an unknown outcome may be part of that order but has no observed success time. Knot does not guarantee atomicity or a shared order across keys.

Full replication also requires convergence. Once mutations settle and no higher-tag entries are still in flight, every healthy replica must eventually hold the greatest installed entry for every key, including tombstones. This requires a surviving source for each entry, healthy storage with capacity, and fair communication and repair opportunities. Quorum success alone does not ensure this. Knot must reconcile and repair replicas in the background without relying on further client requests. This does not promise to reconstruct lost state or finish by a deadline.

An older tagged Put arriving late must not resurrect a deleted value, and an older tagged Delete must not erase a newer Put. Replaying a tagged mutation, including delivery along a different path, must not apply it twice. Replication and repair propagate an existing tagged state, not a new client mutation. These rules do not impose an invocation order on genuinely overlapping client mutations.

If a Store cannot establish freshness, it must report failure rather than return a stale value or stale absence as success. A client timeout is not proof that a mutation did not take effect. Distinguish a known rejection from an unknown outcome; a retry after an unknown outcome must not silently submit a new mutation. A circuit breaker limits repeated attempts to unresponsive peers without weakening or redefining the conditions for success.

## Storage and maintenance

Tarp is the source of truth for each replica's local durable state. Use Tarp's LRU to reduce storage I/O and minimize read latency without weakening consistency. A cache hit is evidence of local state, not cluster freshness.

Tarp owns local persistence, caching, and physical compaction. Knot owns Keyspace isolation, replicated ordering and acknowledgments, the metadata for ordered deletions, and decisions about when that metadata can be discarded. Knot schedules explicit compaction, including key-ordered compaction, in the background when CPU and I/O headroom permit. Foreground operations take priority. Tarp's automatic incremental maintenance is separate from this scheduling. Neither path may lose the state needed to reject stale mutations.

The [v0 storage layout](v0.md#durable-local-state) stores each tag and state atomically in one Tarp value, using distinct key classes for entries, writer reservations, and startup metadata. A recognized replica reopens its existing database with full validation and requires an exact local configuration marker. Initialize only by explicit bootstrap into a new directory and durably publish its parent directory entry before serving; never treat missing, corrupt, uncertain, or foreign storage as initial absence.

A writer may reserve a bounded interval of rounds durably for one key rather than publishing a reservation for every mutation. Each allocation still verifies the local durable ceiling and exceeds its fresh query and all rounds previously issued by that writer for the key. If the Store loses the in-memory position within an interval, resume above its durable ceiling, without reusing any round. This changes neither the quorum nor the durability required of an applied entry.

For a replacement or reservation refill, only a successful Tarp call supplies new confirmed evidence. `NotApplied`, `Unknown`, and `Committed` errors supply no receipt or issued tag and quarantine local storage. A recognized reopen can recover a new entry or increased ceiling after such an error, without turning the failed call into an acknowledgment.

The [v0 maintenance worker](v0.md#repair-and-maintenance) scans bounded pages of live entries independently of foreground requests and offers each original tagged entry to every peer on repeated sweeps. Per-peer backoff leaves later probe opportunities. Optional explicit compaction is admitted only after a foreground idle interval and a free-space check, and requests cancellation when foreground work arrives.

Qualification inspects exact tags before client recovery reads, including a key inserted behind a scan cursor and a target that first failed a repair. Test retained callbacks and durable checkpoint records separately from Tarp's internal cutoff and the deployment's storage qualification.

## API, identity, and configuration

Implement Knot in Go with the standard library and Tarp, ConnectRPC, Protocol Buffers, and Prometheus as the direct product dependency set. Buf and Lean are development tools. The [feasibility construction](feasibility.md) explains how the selected APIs compose under stated assumptions; it does not claim each dependency is indispensable, that there are no transitive dependencies, or that a Go implementation has been verified.

The external API uses ConnectRPC over mTLS. As in [Hitch's transport and identity design](https://github.com/anaregdesign/hitch/blob/main/docs/specification.md#transport-and-identity), distribute a common cluster CA trust bundle, but provision each node instance with its own certificate and private key. Never share node private keys. The Go SDK accepts one or more endpoints. In Kubernetes, typically configure a single Service DNS name and leave replica discovery to Kubernetes. If each node terminates mTLS, include that Service DNS name in each node's certificate DNS SAN. A shared DNS SAN is not a substitute for individual node identity.

The public `StoreService` has `Read`, `Put`, and `Delete`. A read returns either a present value (including empty bytes) or explicit absence. Invalid or unset keys or states are not silently treated as absence. A trusted Store rejection means no Apply for the rejected mutation was or can be dispatched. For an attempted mutation with neither observed success nor trusted rejection, the client reports an unknown outcome, even if the Store has not yet started processing or already certified success. The internal `PeerService` has `Query`, `Apply`, and `Repair`. It carries full tagged values or tombstones, a 16-byte operation token, and member IDs; the exact key, method, and request stream bind the response beyond the echoed token. A durable receipt reports the recipient's installed tag, at least the proposed tag. Peer IDs use the fixed range `0..N-1`, with `1 <= N <= 31`. See [the v0 contract](v0.md#rpc-contract) for the wire and error boundaries.

Receive all external Store settings through environment variables. Following [Flashlight's configuration schema](https://github.com/anaregdesign/flashlight/blob/main/server/internal/config/schema.go), keep each variable's name, type, requiredness, and default (or absence of one) together in one Go configuration source file. Do not copy Flashlight's variable names or defaults.

The [v0 transport contract](v0.md#authenticated-quorums) binds an ordered peer endpoint list to distinct TLS replica identities. Public credentials are a separate cluster role authorized for all v0 Keyspaces; per-Keyspace ACLs are outside v0. The SDK rotates the primary endpoint per operation, can fail over reads on unavailability, and never retries an attempted mutation at application level.

Qualification must observe independent same-nonce streams on one connection, failed identity and slot checks, and an abandoned public mutation that later takes effect without a second client result. Wrong-stream rejection relies on the transport's request/response association, not on an extra field or a globally unique nonce.

## Observability and benchmarks

Expose Prometheus metrics that distinguish replica wait, Tarp processing time, LRU hit rate, and maintenance load. Benchmark read-heavy traffic with hot keys, mixed writes and deletes, replica failure and recovery, and traffic during ordinary and key-ordered compaction. Measure throughput, p99 latency, and failure rate. Record the workload, deployment, settings, and failure or maintenance schedule so measurements are reproducible. Identify the bottleneck, improve it, and repeat under the same conditions. Numeric performance targets are not yet specified.

Each benchmark profile also reports interval observations from the three Stores' existing Prometheus registries. Report query and apply separately, Tarp Get, Put, and Scan separately, cache hits and misses, and automatic and explicit maintenance separately. Quorum and local storage durations can overlap; neither their sum nor per-Store elapsed time summed over the cluster is client latency. Use repeated matched runs and report the observed variation before attributing a client improvement to a change.

The opt-in [workload suite](../benchmarks/README.md) adds a matched read-concurrency comparison, uniform and hot-set mixes across Keyspaces, large overwrites, create/delete churn, isolation and passive recovery, and load during both checkpoint modes. Use fixed attempt counts, seeded inputs, fresh loopback fixtures, and separate foreground, fault-control, and recovery evidence. Count failed reads, rejected mutations, and unknown mutations separately without retrying them. Check key state, workload coverage, and metric validity before accepting a run. These scenarios neither add API operations nor replace the historical qualification benchmark.

The [v0 qualification procedure](v0.md#implementation-qualification) checks accepted per-key histories and durable state independently of Lean. `/metrics` uses the same mTLS listener and requires the public client role.

The conformance run checks independent histories for identical key bytes under distinct Keyspaces, records client invocation and terminal success order, and tests both an observed unknown effect and a rejected attempt with no effect. Use repeated matched workload dry runs for coverage, not as evidence of a speedup or a deployment guarantee.

## Development and releases

| Path | Planned responsibility |
| --- | --- |
| `pb/` | Buf configuration, handwritten schemas in `pb/proto/`, and generated Go and ConnectRPC code in `pb/knot/` |
| `sdk/` | Go client using `pb` |
| `store/` | KVS implementation |
| `docs/` | Specification, design, and operations documentation |
| `formal/` | Lean model and pinned toolchain |
| `benchmarks/` | Reproducible benchmarks |

Apply the [per-slice implementation gate](development.md#per-slice-implementation-gate) before any product code, including the first `.proto` definitions. Define the RPC interfaces and contract-level domain model under `pb/proto/` before writing their Go consumers. These definitions are the source of truth for the interface and model; this specification and the Lean model supply the behavioral and consistency requirements. Follow the [official Buf CLI guide](https://buf.build/docs/cli/): use `buf format`, `buf lint`, and `buf build` to format, lint, and build schemas, and `buf generate` to generate Go and ConnectRPC code. Use the same definitions in the SDK, Store, and contract tests. Change the `.proto` files first when changing the contract; never edit generated code by hand.

The [Protobuf layout](../pb/README.md) separates source files from generated packages without changing module-relative descriptor names, schema imports, or generated Go import paths. Run Buf from `pb/` with `proto` as the module root and source-relative output back into `pb/`. Reject a layout-only migration if the pinned Buf descriptor set or generated bindings change.

Version-control the Buf configuration, pin the Buf CLI and generation plugin versions, and commit `buf.lock` when Buf manages external schema dependencies. The development workflow does not require the Buf Schema Registry.

Follow the [development process](development.md) to keep these artifacts in sync as requirements change.

Use independent Go modules `github.com/anaregdesign/knot/pb`, `/sdk`, and `/store`, with a root `go.work` for development. Each module must resolve its pinned dependencies with `GOWORK=off`, without `replace` directives. Shared wire limits and transport helpers live with `pb`; the Store uses the SDK only in tests. Preserve the generated package and SDK import paths.

Version the Go modules with `pb/v0.MINOR.PATCH`, `sdk/v0.MINOR.PATCH`, and `store/v0.MINOR.PATCH` respectively. The Linux Store image uses the separate root tag `v0.MINOR.PATCH` and publishes to `ghcr.io/anaregdesign/knot-store` for amd64 and arm64. Only a newly pushed canonical root v0 tag in the upstream repository can publish the image after verification. Branches, pull requests, and module tags cannot publish it. See the [v0 release contract](v0.md#release-contract) for dependency and verification rules and the [operations guide](operations.md) for release procedures.

During `v0.x.x`, releases **do not guarantee backward compatibility** for the API, SDK, Protobuf wire format, or persistent format. Breaking changes are allowed. Do not assume that versions can run together or read data written by an older release. Remove code paths that exist only to preserve compatibility. In each Protobuf message, assign the lowest valid field numbers starting at 1 without gaps for compatibility; skip the Protobuf-prohibited range 19000 through 19999 and never use an invalid field number. Do not require `buf breaking` to pass in `v0.x.x`.

Use English for repository documentation, issues, pull requests, and commit messages. Prefer short-lived branches in `type/description` form (for example `docs/initial-specification`) and Conventional Commits (for example `docs: specify Knot's initial contract`). Use standard GitHub Issue labels and link relevant work back to its issue when one exists.

## Open contracts

Dynamic membership, per-Keyspace authorization, and recovery under a lost replica identity are outside the fixed-membership v0 baseline.
