# Fixed-membership v0 qualification

The Go suite exercises three TLS Stores with separate Tarp directories and identities. It checks a minority partition, majority writes, cross-endpoint reads and SDK read failover, one attempted RPC for an unknown mutation, delayed replay in concurrent single-key histories, and background catch-up of a value and tombstone without client reads. Local tests check replay, tag exhaustion, configuration markers, and preservation of tombstones and reservations across both compaction modes and reopen. The process tests kill a Store before processing a request, after durable completion with the response withheld, and after a client has received a successful response. The history search checks the collected histories, not all possible schedules.

`go test -race ./...` passed on Darwin/arm64 with Go 1.27.3 and on Linux/arm64 with Go 1.27.5 and an ext4 Docker volume on LinuxKit 7.0.14. The three-Store partition, TLS and outcome, concurrent replay, and process-stop tests also passed eight consecutive runs on Darwin. Both runs used the exact Tarp `v0.23.0` pin. Repeated runs exposed a healthy Store being quarantined when an unnecessary sample was canceled after quorum success. The adapter now distinguishes a Tarp `NotApplied` cancellation from an uncertain or unhealthy storage outcome. The regression test verifies that the former leaves the Store usable.

These are functional and process-recovery results. They do not qualify cold power loss, device and filesystem flush behavior, or a production storage stack. Validate durable acknowledgment and restart on the intended filesystem, device, mount options, and exact versions before deploying there. A test performed on another Tarp revision does not transfer to this one.

## Workload measurements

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

The candidate is the [bounded durable interval](v0.md#durable-local-state), not an asynchronous entry commit, changed quorum, or lighter fixture. Compare the same binaries' workloads in alternating baseline/after order, and look for fewer mixed-profile Tarp Puts and lower mixed-profile SDK mutation latency across repeated pairs without introducing errors in healthy profiles. Check the other profiles and empirical variation separately.
