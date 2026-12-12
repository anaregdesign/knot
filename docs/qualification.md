# Fixed-membership v0 qualification

The [refined conformance procedure](v0.md#implementation-qualification) complements the historical matched comparison below. Its release-candidate dry runs repeat all nine profiles with the same explicit seed, fixture, and attempt counts. Compare run ranges, keep fault and repair observations separate, and do not infer a production latency, recovery or storage guarantee.

The Go suite exercises three TLS Stores with separate Tarp directories and identities. It checks a minority partition, majority writes, cross-endpoint reads and SDK read failover, one attempted RPC for an unknown mutation, delayed replay in concurrent single-key histories, and background catch-up of a value and tombstone without client reads. Local tests check replay, tag exhaustion, configuration markers, and preservation of tombstones and reservations across both compaction modes and reopen. The process tests kill a Store before processing a request, after durable completion with the response withheld, and after a client has received a successful response. The history search checks the collected histories, not all possible schedules.

`go test -race ./...` passed on Darwin/arm64 with Go 1.27.3 and on Linux/arm64 with Go 1.27.5 and an ext4 Docker volume on LinuxKit 7.0.14. The three-Store partition, TLS and outcome, concurrent replay, and process-stop tests also passed eight consecutive runs on Darwin. Both runs used the exact Tarp `v0.23.0` pin. Repeated runs exposed a healthy Store being quarantined when an unnecessary sample was canceled after quorum success. The adapter now distinguishes a Tarp `NotApplied` cancellation from an uncertain or unhealthy storage outcome. The regression test verifies that the former leaves the Store usable.

These are functional and process-recovery results. They do not qualify cold power loss, device and filesystem flush behavior, or a production storage stack. Validate durable acknowledgment and restart on the intended filesystem, device, mount options, and exact versions before deploying there. A test performed on another Tarp revision does not transfer to this one.

## Refined Store conformance dry runs

On [`2d7e101`](https://github.com/anaregdesign/knot/commit/2d7e101d3e9dcb0e94e126984c86069e0d1288fa), `go vet ./pb/... ./sdk/... ./store/...` and `go test -race ./pb/... ./sdk/... ./store/...` passed. The history suite checked 14 operations per exact key across two Keyspaces, including overlapping Put/Delete/Read and delayed Apply replay on the three-Store mTLS fixture. The observed-outcome case required a pending timed-out mutation to explain a later Read and rejected an interpretation that included the known-rejected attempt as successful. The partition, passive repair and acknowledged process restart were checked separately.

Run the following command three times sequentially, with separate logs, on the same host. These runs used Go `1.27.3` on Darwin/arm64, macOS `26.7.3`, an Apple M3 Max, Tarp `v0.23.0`, and fresh local APFS/SSD databases. The loopback fixture used mTLS, a 1 s phase budget, a 30 ms repair interval, two records per page, and a 50 ms peer cooldown.

```sh
GOMAXPROCS=8 PROFILES=all ATTEMPTS=40 SEED=42 bash benchmarks/run-workloads.sh
```

Each run succeeded on all 440 timed calls (1,320 over three runs): zero failed Reads, rejected mutations, or unknown mutations in the timed phases. Worker counts below were also the observed peak concurrency. Rates and nearest-rank p99 are ranges across the three runs; for at most 40 samples per method, p99 is its slowest observed call.

| Profile or phase | Workers | Successful Read / Put / Delete per run | Attempts/s | p99 Read / Put / Delete (ms) |
| --- | ---: | ---: | ---: | --- |
| `read-1` | 1 | 40 / 0 / 0 | 863.26-1018.82 | 2.43-3.61 / - / - |
| `read-8` | 8 | 40 / 0 / 0 | 1379.74-1783.53 | 7.08-7.76 / - / - |
| `mixed-uniform` | 4 | 28 / 8 / 4 | 59.15-65.53 | 62.35-80.31 / 148.15-244.79 / 199.28-219.96 |
| `mixed-skew` | 4 | 28 / 8 / 4 | 60.91-67.14 | 86.61-106.99 / 204.81-242.29 / 158.25-205.18 |
| `large-overwrite` | 4 | 0 / 40 / 0 | 19.80-21.35 | - / 295.10-345.17 / - |
| `churn` | 4 | 0 / 20 / 20 | 16.91-19.93 | - / 304.84-371.33 / 261.30-309.53 |
| `isolation` / steady | 4 | 40 / 0 / 0 | 844.88-1200.69 | 5.73-10.32 / - / - |
| `isolation` / majority | 4 | 28 / 8 / 4 | 69.80-80.37 | 66.91-85.50 / 150.74-220.80 / 146.60-191.36 |
| `isolation` / restored | 4 | 40 / 0 / 0 | 1016.11-1383.49 | 5.72-10.28 / - / - |
| `compact` | 4 | 28 / 8 / 4 | 57.31-64.94 | 79.81-99.93 / 186.34-222.35 / 216.68-280.48 |
| `key-order` | 4 | 28 / 8 / 4 | 61.24-68.54 | 78.63-116.89 / 149.56-187.91 / 234.99-244.13 |

Each isolation run separately observed one unavailable minority Read, one known-rejected Put, and one unknown Put from one incoming mutation RPC. The minority installed the original value at tag 4 and tombstone at tag 8 (superseding tag 4) **before** resumed client reads, in 301.06, 370.30, and 264.75 ms. Each maintenance run exported one successful checkpoint of the intended mode. The ordinary calls overlapped 32, 27, and 32 timed RPCs; key-ordered calls overlapped 30, 24, and 27. These intervals do not identify the engine's cutoff.

The runner validated phase, Tarp, LRU and checkpoint metrics as well as payloads and churn tombstones. For example, each uniform mix recorded 40 query samples, 12-13 apply samples, 39-41 Tarp Puts, 11-14 scans, and 165-175 LRU hits, with no measured LRU misses or reclaimed bytes. These observations include concurrent work and are not additive latency components. This is coverage and run-to-run variation, not a speedup, a recovery deadline, or qualification of flushes and cold power interruption on the intended device.

## Workload measurements

These are the historical `BenchmarkThreeStore` measurements. The separate [selectable workload suite](../benchmarks/README.md) uses new scenarios; it is not a replacement for the matched reproduction below.

From the repository root, run `benchmarks/run.sh` (`ATTEMPTS=60 REPEATS=2` by default). The measurements below used Go 1.27.3 on Darwin/arm64, an Apple M3 Max, and APFS on the local SSD. The fixture runs three TLS Stores over loopback in one process with separate database directories, a one-second phase budget, a 30 ms repair interval, and a 50 ms peer cooldown. It seeds 16 keys with 1 KiB values, issues one call at a time, and rotates among three single-endpoint SDK clients.

| Profile | Attempts/s, runs 1 / 2 | p99 (ms), runs 1 / 2 | Errors, runs 1 / 2 |
| --- | ---: | ---: | ---: |
| Hot reads | 1,393 / 1,021 | 5.009 / 9.334 | 0% / 0% |
| Mixed (60% Read, 30% Put, 10% Delete) | 32.41 / 38.24 | 96.530 / 91.065 | 0% / 0% |
| Isolation and recovery | 858.8 / 1,010 | 5.692 / 4.145 | 11.67% / 11.67% |
| Ordinary compaction | 1,091 / 1,030 | 6.330 / 5.560 | 0% / 0% |
| Key-ordered compaction | 937.3 / 1,008 | 10.074 / 3.908 | 0% / 0% |

The recovery fixture isolates replica 2 during the middle third of the run, writes a probe key via the majority, and measures background delivery to that replica after reconnecting. Recovery took 53.45 ms and 306.6 ms; the probe write and recovery wait are outside the timed client attempts. Failures are expected when a single-endpoint client contacts the minority or a recovering quorum is still in cooldown. Each compaction run completed one explicit checkpoint started alongside the reads; the fixture bypasses the production idle gate. p99 includes failed calls and, at only 60 samples, is the maximum observed latency.

The original aggregate runs above did not isolate a cause. The benchmark's [interval observations](v0.md#implementation-qualification) use `knot_quorum_wait_seconds` by phase, `knot_tarp_call_seconds` by operation, `knot_tarp_cache_hits_total` and `knot_tarp_cache_misses_total`, and `knot_explicit_compact_seconds` and `knot_tarp_automatic_unlinked_bytes_total`. These show the actual work observed by the three Stores, including background repair. Quorum wait can overlap local Tarp calls, and Tarp calls on different replicas can overlap each other; neither is an additive breakdown of client latency. Compare results with identical counts, tools, filesystem, and fixture settings, keep the individual repeats, and report variation rather than a performance target.

## Bottleneck diagnosis

The instrumented baseline (`b85daf28f90aceb65b4da86b7cd71197e40b2587`) ran all five profiles three times at 120 attempts per profile and `GOMAXPROCS=8` on macOS 26.7.3, Darwin/arm64, with Go 1.27.3 and Tarp v0.23.0 on the same APFS/SSD fixture. In the mixed profile, across the three repeats:

| Observation | Baseline range |
| --- | ---: |
| Mean SDK mutation | 55.30-59.42 ms |
| Mean query / apply phase | 1.37-1.86 / 35.46-37.62 ms |
| Tarp Put count / mean | 192-193 / 29.42-30.45 ms |
| Mean Tarp Get / Scan | 4.07-5.45 / 877-913 us |
| LRU misses / automatic unlinked bytes / explicit checkpoints | 0 / 0 / 0 |

Hot reads had no apply phase and at most one Put from work overlapping the snapshot boundary. In the compaction controls, one deliberate checkpoint took 57-78 ms, but the mixed profile had none. Isolation and recovery did one apply for the untimed probe, not a sustained mutation load. The measured interval may include trailing work from seeding; it also includes background repair and is not summed into client latency.

The mixed workload issues 48 mutations. Before each apply dispatch the coordinator waited for one serialized, durable reservation Put, in addition to the entry Puts at the replicas. The baseline observed about four Puts per mutation in the interval, consistent with one reservation plus installation by all three replicas, including any background catch-up. Together with the short Get timings and no observed cache miss or mixed-profile checkpoint, this identifies durable publication as the expensive path and the per-mutation reservation publication as work the Store can safely amortize. The histograms do not identify how much of any individual apply or Put overlaps, or how much elapsed time will be saved.

## Matched comparison

The [bounded durable reservation window](v0.md#durable-local-state) amortizes the coordinator's reservation Put. Entry Put and durable acknowledgment requirements, quorum rules, and background repair are unchanged. The baseline and window builds used the same benchmark source, settings, Go and Tarp versions, and host and filesystem as the diagnosis above. Four sequential pairs ran all five profiles with 120 attempts each, using a new process and fixture for each run and alternating which build ran first.

| Pair (first build) | Mixed Tarp Puts | Mean SDK mutation (ms) | Attempts/s | p99 (ms) |
| --- | ---: | ---: | ---: | ---: |
| 1 (baseline) | 193 -> 151 | 57.90 -> 43.49 | 39.56 -> 52.21 | 77.45 -> 71.55 |
| 2 (window) | 193 -> 149 | 62.38 -> 42.89 | 36.43 -> 52.13 | 74.52 -> 67.40 |
| 3 (baseline) | 192 -> 150 | 62.18 -> 43.07 | 36.99 -> 52.17 | 78.44 -> 64.02 |
| 4 (window) | 193 -> 149 | 55.33 -> 45.05 | 42.12 -> 50.05 | 71.36 -> 75.15 |

Values are baseline -> window. The mixed workload issued 48 mutations in every run. The median paired change was **22.3% fewer observed Tarp Puts** (21.8-22.8%), **27.8% lower mean SDK mutation latency** (18.6-31.2%), and **36.5% more attempts/s** (18.8-43.1%). Mean Tarp Put duration rose from 29.00-32.30 ms to 33.84-35.24 ms: the measured win is doing fewer writes, not making individual writes faster. Mixed p99 fell in three pairs but rose 5.3% in the fourth. At 120 attempts, p99 is the second-slowest call, including failures where applicable.

### Phase and storage observations

| Profile | Mean query (ms) | Tarp Puts | Tarp scans | LRU hits |
| --- | ---: | ---: | ---: | ---: |
| Hot | 0.338-0.385 -> 0.336-0.384 | 1 -> 0-1 | 12-14 -> 12-13 | 406-423 -> 403-415 |
| Mixed | 1.356-1.947 -> 1.516-1.706 | 192-193 -> 149-151 | 186-198 -> 143-162 | 1183-1234 -> 1034-1112 |
| Isolation and recovery | 0.408-0.488 -> 0.445-0.594 | 4-5 -> 5 | 31-43 -> 29-50 | 408-446 -> 396-476 |
| Ordinary compaction | 0.298-0.393 -> 0.314-0.411 | 1 -> 0-1 | 14-15 -> 14-15 | 414-424 -> 416-423 |
| Key-ordered compaction | 0.254-0.379 -> 0.262-0.357 | 0-1 -> 0-1 | 13-26 -> 12-15 | 405-458 -> 412-423 |

Ranges are across the four runs per build. Each run saw 120 queries, plus one for the untimed recovery probe in that profile. There were 48 mixed applies (means 35.25-39.59 -> 36.97-38.70 ms), one recovery probe apply (23.98-26.34 -> 24.15-26.16 ms), and none in the other profiles. Mixed mean Tarp Get and Scan times were 4.04-8.77 -> 4.63-5.24 us and 603-1241 -> 111-941 us, respectively. No LRU misses or automatic unlinked bytes were observed. Ordinary compaction completed one explicit checkpoint per run (56.30-68.10 -> 55.98-62.55 ms), as did key-ordered compaction (56.80-157.83 -> 53.93-63.57 ms). No other profile observed an explicit checkpoint.

The lower mixed scan and cache-hit counts are consistent with fewer opportunities for background work in a shorter interval, not a faster cache or a changed repair policy. The signals include background work and can overlap; their durations are not an additive breakdown of client latency.

### Control profiles and variation

| Profile | Attempts/s | p99 (ms) |
| --- | ---: | ---: |
| Hot | 1015-1332 -> 1150-1246 | 4.19-14.04 -> 7.55-9.37 |
| Isolation and recovery | 926.8-1064 -> 845.1-999.1 | 4.89-8.94 -> 7.04-9.79 |
| Ordinary compaction | 1237-1459 -> 1065-1360 | 6.84-7.36 -> 5.90-9.59 |
| Key-ordered compaction | 1086-1797 -> 1247-1807 | 3.27-15.62 -> 3.44-8.61 |

All healthy profiles had zero errors. Every recovery run repaired its probe and had the same 13 expected errors out of 120 attempts. In the five-profile runs, recovery-profile throughput was 4.4-13.6% lower in all four pairs, and the untimed probe took 133.9-259.2 -> 94.08-321.7 ms to reach the reconnected replica. Six additional alternating pairs ran recovery alone to see whether this slowdown repeated without the preceding profiles: paired attempts/s changed by -9.5% to +18.1% (median +4.0%), all probes repaired, and the error count stayed at 13. Standalone probe recovery times also varied (91.85-278.6 -> 80.85-264.3 ms). The slowdown did not repeat consistently in isolation; these results do not establish its cause or a recovery speedup.

These are observed ranges, not confidence intervals. The measured gain applies to a single hot key with 40% mutations in this loopback fixture. Window reuse, eviction, storage and scheduling can change the result. This does not qualify general tail latency, multi-host throughput, or production storage behavior.

### Reproduce the pairs

Run from the repository root on one host, using the same Go version and a `TMPDIR` on the same filesystem for both builds. Build both before timing, run the binaries sequentially, and retain the separate logs:

```sh
set -eu
out=$(mktemp -d)
git worktree add --detach "$out/baseline" b85daf28f90aceb65b4da86b7cd71197e40b2587
git worktree add --detach "$out/window" 0ac0740f5d4f0b6ed66221563615003676dee000
export GOMAXPROCS=8
for build in baseline window; do
  (cd "$out/$build" && go test -c -o "$out/$build.test" ./store)
done
for pair in 1 2 3 4; do
  if [ "$((pair % 2))" -eq 1 ]; then
    set -- baseline window
  else
    set -- window baseline
  fi
  for build do
    "$out/$build.test" -test.run='^$' -test.bench='^BenchmarkThreeStore$' \
      -test.benchtime=120x -test.count=1 >"$out/pair-$pair-$build.txt"
  done
done
git worktree remove "$out/baseline"
git worktree remove "$out/window"
printf 'Logs and binaries: %s\n' "$out"
```

For the recovery-only comparison, use `-test.bench='^BenchmarkThreeStore$/^failure-recovery$'`, six pairs, and a separate log prefix. For each matched metric, compute `(window / baseline - 1) * 100` within each pair before summarizing the changes.
