# Store design verification record

The [detailed design](detailed-design.md) is the implementation handoff. This record covers a design refinement of the fixed-membership baseline at `cae4a2a61762cc420b7818214c11966971871b9a`, not certification of the Go Store.

## Reproduce the check

Install [Elan](https://github.com/leanprover/elan) and run from the repository root:

```sh
bash formal/check.sh
```

The check passed locally on Darwin arm64 with [Lean 4.24.0](../formal/lean-toolchain), commit `797c613eb9b6d4ec95db23e3e00af9ac6657f24b`. [Lean CI](../.github/workflows/lean.yml) uses the same script. It checks `QuorumRegister`, `Protocol`, `V0Contracts`, `StoreMachine`, `StoreRefinement`, `StoreRepair`, and `StoreExamples` in dependency order, writing only temporary compiled modules. It then runs [`Verification.lean`](../formal/Verification.lean) for theorem statements and axiom dependencies. Every source check uses `-DwarningAsError=true`. The models use only Lean's standard library.

The [public contracts](detailed-design.md#5-boundaries-supplied-by-the-pinned-primitives) used in this review are for the existing versions, not new dependencies:

| Boundary | Version reviewed |
| --- | --- |
| Language, synchronization, transport | Go module/workspace minimum `1.26.0`; preflight and digest-pinned image builder `1.27.5` |
| Storage | Tarp `v0.23.0`, revision [`23c2f846adfadc01770bcc90a9d6e18a2214f6e7`](https://github.com/anaregdesign/tarp/commit/23c2f846adfadc01770bcc90a9d6e18a2214f6e7) |
| RPC and wire | ConnectRPC Go `v1.21.1`; Protobuf Go runtime `v1.36.12` |
| Metrics | Prometheus Go client `v1.25.0` |
| Schema development | Buf `1.72.0`, `protoc-gen-go v1.36.11`, and `protoc-gen-connect-go v1.21.1` |

## Statements and boundaries

1. [`StoreMachine.lean`](../formal/StoreMachine.lean) defines allowed transitions over exact keys, member slots, immutable request references, local modes, and storage outcomes. It starts with recognized empty replicas; bootstrap authorization and actual opening of intact storage are adapter premises. It does not contain `Protocol.Accepted` as a guard.
2. In [`StoreRefinement.lean`](../formal/StoreRefinement.lean), `durable_refines` relates concrete whole-record transitions to the abstract maximum install. An unrelated key's delivery leaves the projected record alone. Sample references are proved to be after a matching query; replies occupy distinct fixed slots; every published delivery comes from a selected entry or a captured snapshot. The reservation invariant bounds all selected rounds by the concrete cursor and ceiling. A refill may advance the ceiling on error but cannot issue a tag on that path. These facts derive `Protocol.ValidAt` at each time and thus `projection_accepted`.
3. This projection retains event indices even when it erases events for other keys. It erases readiness transitions from the abstract durable-value view: the abstract `online` predicate does not certify real availability. The concrete guards require readiness where new local evidence is generated. It also erases cancellation from the register view, because abandoning an attempt is not a successful response and cannot recall in-flight work. For a finite reachable history with `1 <= N <= 31`, `observed_success_iff_response` and `multiplexed_linearizes` give the legal per-key sequential completion in real-time order via `Protocol.accepted_log_linearizes`. They do not prove a joint order across keys.
4. `matched_ack_durable` ties a counted ACK to the resulting local tag. `uncertain_cannot_supply_ack` excludes all non-confirmed publication results. `observed_rejection_never_dispatched` traces observed rejection to a server seal that excludes dispatch both before and after the rejection. `abandonment_cannot_be_followed_by_observed_success` constrains the SDK outcome, not what the Store may later publish. `recognized_reopen_preserves_frontier` preserves entries and ceilings across that modeled transition; it assumes the selected local lineage was retained. `same_key_same_tag` derives state identity from accepted entry origins and unique issuance, not from TLS or tag equality alone.
5. In [`StoreRepair.lean`](../formal/StoreRepair.lean), `scan_cursor_strict` proves the bytewise lower-bound rule, and `stable_key_gets_offers` uses `bounded_scan_covers_index` and `RepeatedPages` to derive repeated offers for any stable index. `bounded_sweeps_converge` follows those offers through guarded capture and confirmed apply to `Protocol.repair_converges_from_capture`. It requires a surviving maximum at the cut, no later publication of a greater tag, repeated eligible page/peer offers, and eventual confirmed receipt of an offer **captured at or after the cut** for each healthy non-source target. The offer need not assume any payload. Per-key results combine over a finite key set via `Protocol.repair_all_keys`; initial absence requires no tag-zero repair. No fairness premise is used by the safety proof.

Evidence and assumptions are deliberately separate. Whole-record publication and recognized reopen abstract Tarp's documented old/new selector outcomes on an honest storage stack; the marker does not rule out a complete stale copy. Correct role issuance, authentic request/reply binding, non-Byzantine sender provenance, local serialization, and immutable buffer ownership must be established by the adapters and deployment. The proof does not validate Go, Protobuf, TLS, `fsync`, process/image lineage, transport retries, or the mapping of SDK read failover to a user call. Nor does it prove that real scans and timers satisfy `RepeatedPages` or `FairDelivery`. Maintenance is logically preserving under the engine's checkpoint contract; storage and release conformance, Prometheus observations, capacity, and time to recover are independent tests or measurements.

The [invocation qualification contract](detailed-design.md#3-invocation-and-message-transitions) adds checks for slot enumeration, the earlier query on the exact stream, wrong phases, and unambiguous rejection parsing. `Verification.lean` prints the axiom dependencies of these refinements. They do not model an arbitrary TLS implementation or allow a synthetic wire error to establish dispatch state independently of the server transition.

## Reachable and adverse traces

[`StoreExamples.lean`](../formal/StoreExamples.lean) checks traces with the kernel's `decide`, including:

| Checked trace | Result |
| --- | --- |
| `multiplexed_reachable`, `visible_results` | A 51-event execution over three replicas uses identical key bytes and repeated nonces in two Keyspaces. Both keys use tag 4 with different values. The empty value can be published without an ACK on an uncertain path; the server later certifies using other replicas, but the SDK never observes success. Reopen keeps the confirmed reservation ceiling of 32. A Delete at tag 100 catches the third replica up without a client read. Neither a delayed old page nor a repeated Apply revives the value; a later unanimous read observes the tombstone. The second Keyspace keeps its value. |
| `mixed_read_requires_writeback` | A mixed quorum cannot certify a fast path. Confirmed write-back installs the chosen entry and enables the response. |
| `rejection_and_uncertain_reservation`, `uncertain_old_frontier_is_also_reachable` | Trusted rejection seals against dispatch. An uncertain refill can persist a ceiling without an issued mutation. An uncertain Apply may also leave the old entry selected and cannot serve a new local sample. |
| `timeout_before_first_query_can_leave_observable_write` | Abandonment before the first query may still leave a write that a later read observes. After the first query, a crash and reopen cannot resume the old collector's dispatch. |
| `earlier_page_survives_quarantine_not_restart`, `bad_evidence_rejected` | A captured page can be offered after source quarantine but not by a restarted source using the old capture. Reused nonces and identical key bytes do not make a wrong key or stream valid. Duplicate-slot votes, the wrong method, an uncertain apply used as an ACK, a foreign marker, success observed after abandonment, and a new dispatch after a fast certificate fail their guards. |

## Axiom audit

`#print axioms` reported the following dependencies, in namespace `Knot.Store`. There was no `Classical.choice`, `sorryAx`, or custom axiom in the audited theorems.

| Reported dependencies | Statements |
| --- | --- |
| None | `uncertain_cannot_supply_ack` |
| `propext` | `durable_refines`, `delivery_does_not_change_other_keys`, `matched_ack_durable`, `repair_does_not_change_ceilings`, `scan_cursor_strict` |
| `propext`, `Quot.sound` | `projection_accepted`, `multiplexed_linearizes`, `observed_success_iff_response`, `abandonment_cannot_be_followed_by_observed_success`, `observed_rejection_never_dispatched`, `recognized_reopen_preserves_frontier`, `same_key_same_tag`, `stable_key_gets_offers`, `bounded_sweeps_converge`, `initial_absence_needs_no_repair`, `Examples.multiplexed_reachable`, `Examples.bad_evidence_rejected` |
