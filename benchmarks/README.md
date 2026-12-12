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

Both Keyspaces use the same key-byte vocabulary but distinct payloads. Go's seeded `math/rand/v2` PCG selects slots and payload bytes before timing. Reads use the same slot vector regardless of worker count. Mixed workers each own four keys in each Keyspace; each worker alternates Keyspaces, shuffles the same ten-method mix per block, and draws uniformly within its own keys. The skewed profile uses exactly 9 of each 10 slots on the hot subset (one key per lane and Keyspace), with the remaining slot drawing from the cold keys. The mixes deliberately serialize each key's mutations within one lane so exact expected values can be checked while other keys run concurrently. This measures hot-set locality, not unconstrained concurrent writers to a single key.

## What the runner checks

Workers use the public SDK against single-endpoint clients. The fixture has 1 s phase budgets, a 30 ms repair interval with two records per page, and a 50 ms peer cooldown. Each SDK call has a deadline; any unexpected error fails the scenario after recording the timed outcomes. No mutation is retried. Reads compare the precise planned value or absence, and post-drain checks compare final state via the SDK. Churn also requires an installed positive-tag tombstone for every pair. These checks supplement, not replace, the concurrent history tests.

Isolation blocks both directions of replica 2's peer links. The majority must still serve foreground traffic. Untimed controls verify the minority cannot read or obtain a successful mutation (explicit rejection), and a dropped Apply produces one unknown Put, not a retry. While still isolated, separate majority Put and Delete probes create a new value and supersede the pre-partition value with a tombstone. The isolated Store must still have the previous states. After reconnecting, use only local samples until both probes match the majority's original tags and payloads. Only then send foreground calls to the restored Store. The unknown probe is not a definitive mutation result and is not one of the recovery probes.

The maintenance profiles invoke the same explicit checkpoint path as production, deliberately bypassing its idle gate while retaining the free-space check. Require exactly one successful sample of the intended mode and overlap between the checkpoint call and at least one timed SDK call. This establishes observable overlap of call intervals, not which I/O ran concurrently or whether production would schedule a checkpoint under that load. Failure to observe repair, expected outcomes, or checkpoint coverage invalidates the run.

## Read the results

`KNOT_WORKLOAD` JSON records include profile and phase, seed and value size, actual workers and peak simultaneous calls, attempts and distinct keys per Keyspace, hot-set access count, elapsed time, and attempted and successful rates. Each attempted operation type reports its sample count, success, failed Read, explicitly rejected mutation, unknown mutation, and nearest-rank p99 over completed calls independent of outcome. The separate recovery record reports the verified controls and passive catch-up time, not additional timed successes.

Prometheus deltas bracket each timed phase outside SDK timing. They report phase and Tarp histogram counts and means, LRU counters, automatic unlinked bytes, and explicit checkpoints by mode. Background work and local calls on different replicas can overlap; do not add these elapsed sums or attribute all delta samples to clients. Invalid numbers, decreasing counters, missing required observations, or inconsistent sample counts invalidate the run.

The profile design draws on Hitch's [workload runner](https://github.com/anaregdesign/hitch/blob/7bf21ec2bd6e39341b066dca9692b00fac76a6cf/benchmarks/README.md) and [measurement method](https://github.com/anaregdesign/hitch/blob/7bf21ec2bd6e39341b066dca9692b00fac76a6cf/docs/workload-benchmark.md), not its batch, scan, transaction or shard topology. A bounded dry run qualifies the scenario and evidence pipeline only. It does not establish production performance, a tail-latency target, power-loss behavior or a recovery SLA.
