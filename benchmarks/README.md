# Knot workload scenarios

Run the bounded suite from the repository root with the Go workspace active. It starts three Stores on loopback with mTLS, distinct identities and separate temporary Tarp directories. It needs no Docker, external service or Prometheus server.

```sh
GOMAXPROCS=8 PROFILES=all ATTEMPTS=40 SEED=42 bash benchmarks/run-workloads.sh
```

`PROFILES` defaults to `all` and accepts a comma-separated list in run order. `ATTEMPTS` is per timed phase, defaults to 40, and must be a multiple of 40 between 40 and 400. `SEED` is an unsigned 64-bit integer (default 42). For measurements, run repeated pairs with the same settings, filesystem and toolchain, save separate logs, and alternate the selected profile order. Each profile uses a fresh fixture. The previous `benchmarks/run.sh` and [matched reservation comparison](../docs/qualification.md#matched-comparison) are unchanged.

| Profile | Timed traffic | Seeded corpus |
| --- | --- | --- |
| `read-1`, `read-8` | Identical uniformly drawn Read slots with 1 or 8 closed-loop workers | 16 keys per Keyspace, 1 KiB each |
| `mixed-uniform`, `mixed-skew` | 4 workers, 70% Read, 20% Put, 10% Delete; only the target selection changes | 16 keys per Keyspace, 1 KiB each |
| `large-overwrite` | 4 workers repeatedly Put distinct 64 KiB values to existing keys | 4 keys per Keyspace, 64 KiB each |
| `churn` | 4 workers Put then Delete each fresh key; verify the resulting tombstones | No seed records; half of `ATTEMPTS` create/delete pairs |
| `isolation` | A steady Read phase, a mixed phase continuing via the two majority Stores, and a restored Read phase through the former minority; controls and passive recovery are separate | 16 keys per Keyspace, 1 KiB each, plus a pre-partition probe value |
| `compact`, `key-order` | Matched uniform mixes with one ordinary or key-ordered explicit checkpoint on Store 0 | 16 keys per Keyspace, 1 KiB each |

Both Keyspaces use the same key-byte vocabulary but distinct payloads. Go's seeded `math/rand/v2` PCG selects slots and payload bytes before timing. Reads alternate Keyspaces and use the same slot vector regardless of worker count. Mixed workers each own four keys in each Keyspace; each worker alternates Keyspaces, shuffles the same ten-method mix per block, and draws uniformly within its own keys. The skewed profile uses exactly 9 of each 10 slots on the hot subset (one key per lane and Keyspace), with the remaining slot drawing from the cold keys. The mixes deliberately serialize each key's mutations within one lane so exact expected values can be checked while other keys run concurrently. This measures hot-set locality, not unconstrained concurrent writers to a single key.

## What the runner checks

Workers use the public SDK against single-endpoint clients. The fixture has 1 s quorum-phase budgets, a 30 ms repair interval with two records per page, and a 50 ms peer cooldown. Each SDK call has a 4 s deadline; any unexpected error fails the scenario after recording the timed outcomes. No mutation is retried. Reads compare the precise planned value or absence, and post-drain checks compare final state via the SDK. Churn also requires an installed positive-tag tombstone for every pair. These checks supplement, not replace, the concurrent history tests.

Isolation rejects peer RPCs in both directions of replica 2's links at the fixture's HTTP handlers; it is not a network or process failure. The majority must still serve foreground traffic. Untimed controls verify the minority cannot read or obtain a successful mutation (explicit rejection), and a dropped Apply produces one unknown Put, not a retry. While still isolated, separate majority Put and Delete probes create a new value and supersede the pre-partition value with a tombstone. The isolated Store must still have the previous states. After reconnecting, use only local samples until both probes match the majority's original tags and payloads. Only then send foreground calls to the restored Store. The unknown probe is not a definitive mutation result and is not one of the recovery probes.

The maintenance profiles invoke the same explicit checkpoint path as production, deliberately bypassing its idle gate while retaining the free-space check. Require exactly one successful sample of the intended mode and overlap between the checkpoint call and at least one timed SDK call. This establishes observable overlap of call intervals, not which I/O ran concurrently or whether production would schedule a checkpoint under that load. Failure to observe repair, expected outcomes, or checkpoint coverage invalidates the run.

## Read the results

`KNOT_WORKLOAD` JSON records include profile and phase, seed and value size, reached Store IDs, actual workers and peak simultaneous calls, attempts and distinct keys per Keyspace, hot-set access count, elapsed time, and attempted and successful rates. Each attempted operation type reports its sample count, success, failed Read, explicitly rejected mutation, unknown mutation, and nearest-rank p99 over completed calls independent of outcome. The separate recovery record reports the verified controls and passive catch-up time, not additional timed successes.

Prometheus deltas bracket each timed phase outside SDK timing. They report phase and Tarp histogram counts and means, LRU counters, automatic unlinked bytes, and explicit checkpoints by mode. Background work and local calls on different replicas can overlap; do not add these elapsed sums or attribute all delta samples to clients. Invalid numbers, decreasing counters, missing required observations, or inconsistent sample counts invalidate the run.

The profile design draws on Hitch's [workload runner](https://github.com/anaregdesign/hitch/blob/7bf21ec2bd6e39341b066dca9692b00fac76a6cf/benchmarks/README.md) and [measurement method](https://github.com/anaregdesign/hitch/blob/7bf21ec2bd6e39341b066dca9692b00fac76a6cf/docs/workload-benchmark.md), not its batch, scan, transaction or shard topology. A bounded dry run qualifies the scenario and evidence pipeline only. It does not establish production performance, a tail-latency target, power-loss behavior or a recovery SLA.

## Executed dry run

The [refined Store conformance repeats](../docs/qualification.md#refined-store-conformance-dry-runs) record three later runs with the same workload configuration, including attempts/s and variation. The single-run record below remains the original workload dry run.

The command above passed on `a7679121172c8f1b658c6d8206d669e33f2a94ce` with Go 1.27.3, Tarp v0.23.0, an Apple M3 Max on macOS 26.7.3 (Darwin/arm64), and temporary databases on local APFS. All nine profiles completed in about 24 seconds. All 440 timed attempts succeeded and no timed mutation was rejected or unknown. SDK values/absence, installed churn tombstones, all planned phase and method counts, and finite, nonnegative metric observations were checked. The latencies below are single-run coverage evidence; with 40 or fewer samples per method, p99 is that method's slowest sample.

| Profile / phase | Peak calls | Successful Read / Put / Delete | p99 by method (ms) | Coverage |
| --- | ---: | ---: | --- | --- |
| `read-1` | 1 | 40 / 0 / 0 | Read 2.17 | 12 distinct keys in each Keyspace |
| `read-8` | 8 | 40 / 0 / 0 | Read 13.31 | Same key selection as `read-1` |
| `mixed-uniform` | 4 | 28 / 8 / 4 | Read 73.64, Put 192.68, Delete 212.71 | 11/40 hot-set draws, 23 distinct keys |
| `mixed-skew` | 4 | 28 / 8 / 4 | Read 93.99, Put 213.20, Delete 173.12 | 36/40 hot-set draws, 12 distinct keys |
| `large-overwrite` | 4 | 0 / 40 / 0 | Put 252.97 | Checked final 64 KiB payloads on eight keys |
| `churn` | 4 | 0 / 20 / 20 | Put 614.78, Delete 663.60 | 20 fresh keys with installed tombstones and SDK absence |
| `isolation` / steady | 4 | 40 / 0 / 0 | Read 6.06 | Reads through all three Stores |
| `isolation` / majority | 4 | 28 / 8 / 4 | Read 77.38, Put 148.32, Delete 203.20 | Only Stores 0 and 1 served these calls |
| `isolation` / restored | 4 | 40 / 0 / 0 | Read 7.04 | All calls went through Store 2 after passive repair |
| `compact` | 4 | 28 / 8 / 4 | Read 69.67, Put 193.82, Delete 241.36 | One ordinary checkpoint overlapped 24 calls |
| `key-order` | 4 | 28 / 8 / 4 | Read 91.22, Put 190.99, Delete 227.85 | One key-ordered checkpoint overlapped 23 calls |

Outside the timed phases, the minority returned one unavailable Read and one explicitly rejected Put. The dropped Apply returned one unknown Put with exactly one incoming mutation RPC. After links were restored, local samples observed the new value at its original tag `4` and the tombstone of the older probe at tag `8` (superseding tag `4`) after 342 ms, before any resumed SDK calls. Neither the probe time nor the intentional failures enter the timed rates or quantiles.
