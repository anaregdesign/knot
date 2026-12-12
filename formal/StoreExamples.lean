import StoreRepair

namespace Knot.Store.Examples

open V0 (Key Phase ReservationWindow)

private def config : Config := ⟨fun i => [UInt8.ofNat (i + 1)]⟩
private def alpha : Key := ⟨[97], [0]⟩
private def beta : Key := ⟨[98], [0]⟩

private def a : Call 3 := ⟨alpha, 0, .mutate (some []), 7⟩
private def b : Call 3 := ⟨beta, 0, .mutate (some [42]), 7⟩
private def emptyValue : Entry := ⟨4, some []⟩
private def betaValue : Entry := ⟨4, some [42]⟩
private def tombstone : Entry := ⟨100, none⟩

private def packet (stamp rpc : Nat) (c : Call 3) (peer : Fin 3)
    (phase : Phase) (payload : α) : Answer 3 α :=
  ⟨stamp, rpc, ⟨peer, peer, c.owner, c.nonce, phase⟩, payload⟩

private def pair (i : Fin 3) (x : α) (j : Fin 3) (y : α) : Protocol.Votes 3 α :=
  fun peer => if peer = i then some x else if peer = j then some y else none

private def reads : List (Action 3) :=
  [.invoke a, .query a 0 0, .invoke b, .query b 2 0,
   .sample a 0 1 0 0 initial, .sample b 2 3 0 0 initial,
   .query a 0 1, .sample a 0 6 1 0 initial,
   .query b 2 1, .sample b 2 8 1 0 initial]

private def aq : Join 3 :=
  ⟨a, 0, pair 0 (packet 4 1 a 0 .query initial) 1 (packet 7 6 a 1 .query initial)⟩
private def bq : Join 3 :=
  ⟨b, 2, pair 0 (packet 5 3 b 0 .query initial) 1 (packet 9 8 b 1 .query initial)⟩
private def allocation1 : Allocation := .write 0 true ⟨1, 32, true⟩
private def betaACK : Completion 3 :=
  .applied (pair 0 (packet 14 13 b 0 .apply 4) 2 (packet 15 13 b 2 .apply 4))
private def alphaACK : Completion 3 :=
  .applied (pair 1 (packet 20 12 a 1 .apply 4) 2 (packet 21 12 a 2 .apply 4))

private def lostWrite : List (Action 3) :=
  reads ++ [
    .choose aq allocation1, .choose bq allocation1,
    .dispatch aq allocation1 10, .dispatch bq allocation1 11,
    .apply bq allocation1 11 13 0 0 .confirmed,
    .apply bq allocation1 11 13 2 0 .confirmed,
    .certify bq allocation1 11 betaACK, .observe bq allocation1 11 betaACK 16,
    .abandon a 0, .apply aq allocation1 10 12 0 0 .uncertainNew,
    .apply aq allocation1 10 12 1 0 .confirmed,
    .apply aq allocation1 10 12 2 0 .confirmed,
    .certify aq allocation1 10 alphaACK, .capture alpha 1 emptyValue,
    .crash 0, .reopen 0 true (some [1])]

private def del : Call 3 := ⟨alpha, 0, .mutate none, 7⟩
private def dq : Join 3 :=
  ⟨del, 26, pair 0 (packet 28 27 del 0 .query emptyValue) 1 (packet 30 29 del 1 .query emptyValue)⟩
private def allocation2 : Allocation := .write 32 true ⟨33, 64, true⟩
private def delACK : Completion 3 :=
  .applied (pair 0 (packet 33 32 del 0 .apply 100) 1 (packet 34 32 del 1 .apply 100))

private def readAlpha : Call 3 := ⟨alpha, 2, .get, 7⟩
private def rq : Join 3 :=
  ⟨readAlpha, 43, pair 1 (packet 45 44 readAlpha 1 .query tombstone)
    2 (packet 47 46 readAlpha 2 .query tombstone)⟩

private def recovered : List (Action 3) :=
  lostWrite ++ [
    .invoke del, .query del 26 0, .sample del 26 27 0 0 emptyValue,
    .query del 26 1, .sample del 26 29 1 0 emptyValue,
    .choose dq allocation2, .dispatch dq allocation2 31,
    .apply dq allocation2 31 32 0 0 .confirmed, .apply dq allocation2 31 32 1 0 .confirmed,
    .certify dq allocation2 31 delACK, .observe dq allocation2 31 delACK 35,
    .capture alpha 1 tombstone, .offer alpha 37 1 2 tombstone,
    .repair alpha 37 38 1 2 1 tombstone .confirmed,
    .offer alpha 23 1 2 emptyValue, .repair alpha 23 40 1 2 1 emptyValue .confirmed,
    .apply aq allocation1 10 12 2 0 .confirmed,
    .invoke readAlpha, .query readAlpha 43 1, .sample readAlpha 43 44 1 2 tombstone,
    .query readAlpha 43 2, .sample readAlpha 43 46 2 2 tombstone,
    .choose rq .read, .certify rq .read 48 .fast, .observe rq .read 48 .fast 49]

set_option maxRecDepth 8192 in
set_option maxHeartbeats 4000000 in
theorem multiplexed_reachable : Reachable config (events recovered) :=
  finite_reachable _ _ (by decide)

set_option maxRecDepth 8192 in
theorem visible_results :
    Protocol.response (project (events recovered) alpha) 51 10 = none ∧
    Protocol.response (project (events recovered) beta) 51 11 = some 17 ∧
    Protocol.response (project (events recovered) alpha) 51 31 = some 36 ∧
    Protocol.response (project (events recovered) alpha) 51 48 = some 50 ∧
    record (events recovered) 0 alpha 20 = emptyValue ∧
    mode (events recovered) 0 20 = .quarantined ∧
    (window (events recovered) 0 alpha 26).ceiling = 32 ∧
    record (events recovered) 2 alpha 39 = emptyValue ∧
    record (events recovered) 2 alpha 43 = tombstone ∧
    record (events recovered) 2 beta 43 = betaValue := by decide

private def next (xs : List (Action 3)) (candidate : Action 3) : Prop :=
  Step config (events (xs ++ [candidate])) xs.length

private instance (xs : List (Action 3)) (candidate : Action 3) : Decidable (next xs candidate) :=
  inferInstanceAs (Decidable (Step _ _ _))

private def sameNonceWrongKey : Join 3 :=
  ⟨a, 0, pair 0 (packet 5 3 a 0 .query initial) 1 (packet 7 6 a 1 .query initial)⟩
private def repeatedMember : Join 3 :=
  ⟨a, 0, pair 0 (packet 4 1 a 0 .query initial) 1 (packet 4 1 a 0 .query initial)⟩
private def wrongMethod : Join 3 :=
  ⟨a, 0, pair 0 (packet 4 1 a 0 .apply initial) 1 (packet 7 6 a 1 .query initial)⟩
private def wrongStream : Join 3 :=
  ⟨a, 10, aq.replies⟩
private def ambiguousAck : Completion 3 :=
  .applied (pair 0 (packet 19 12 a 0 .apply 4) 1 (packet 20 12 a 1 .apply 4))

set_option maxRecDepth 8192 in
theorem bad_evidence_rejected :
    V0.checkedReceipt (packet 5 3 b 0 .query initial).wire 0 a.owner a.nonce .query = true ∧
    ¬ next reads (.choose sameNonceWrongKey allocation1) ∧
    ¬ next reads (.choose repeatedMember allocation1) ∧
    ¬ next reads (.choose wrongMethod allocation1) ∧
    ¬ next (reads ++ [.invoke a]) (.choose wrongStream allocation1) ∧
    ¬ next (lostWrite.take 22) (.certify aq allocation1 10 ambiguousAck) ∧
    ¬ next (lostWrite.take 25) (.reopen 0 true (some [2])) ∧
    ¬ next lostWrite (.observe aq allocation1 10 alphaACK 22) := by decide

private def rejected : List (Action 3) :=
  reads ++ [.choose aq allocation1, .reject a 0, .seeRejection a 0 11]

private def reservedButUnconfirmed : List (Action 3) :=
  reads ++ [.reserveError aq .uncertainNew ⟨1, 32, true⟩,
    .reject a 0, .seeRejection a 0 11, .crash 0, .reopen 0 true (some [1])]

set_option maxRecDepth 8192 in
theorem rejection_and_uncertain_reservation :
    Reachable config (events rejected) ∧ ¬ next rejected (.dispatch aq allocation1 10) ∧
    Reachable config (events reservedButUnconfirmed) ∧
    (window (events reservedButUnconfirmed) 0 alpha 15).ceiling = 32 ∧
    (window (events reservedButUnconfirmed) 0 alpha 15).retained = false ∧
    record (events reservedButUnconfirmed) 0 alpha 15 = initial := by
  refine ⟨finite_reachable _ _ (by decide), by decide, finite_reachable _ _ (by decide), by decide⟩

private def readBeta : Call 3 := ⟨beta, 1, .get, 7⟩
private def mixed : Join 3 :=
  ⟨readBeta, 26, pair 0 (packet 28 27 readBeta 0 .query betaValue)
    1 (packet 30 29 readBeta 1 .query initial)⟩
private def readACK : Completion 3 :=
  .applied (pair 0 (packet 33 32 readBeta 0 .apply 4) 1 (packet 34 32 readBeta 1 .apply 4))
private def mixedPrefix : List (Action 3) :=
  lostWrite ++ [.invoke readBeta, .query readBeta 26 0, .sample readBeta 26 27 0 1 betaValue,
    .query readBeta 26 1, .sample readBeta 26 29 1 1 initial, .choose mixed .read]
private def mixedCompleted : List (Action 3) :=
  mixedPrefix ++ [.dispatch mixed .read 31, .apply mixed .read 31 32 0 1 .confirmed,
    .apply mixed .read 31 32 1 1 .confirmed, .certify mixed .read 31 readACK,
    .observe mixed .read 31 readACK 35]

set_option maxRecDepth 8192 in
set_option maxHeartbeats 4000000 in
theorem mixed_read_requires_writeback :
    ¬ next mixedPrefix (.certify mixed .read 31 .fast) ∧
      Reachable config (events mixedCompleted) ∧ record (events mixedCompleted) 1 beta 37 = betaValue ∧
      Protocol.response (project (events mixedCompleted) beta) 37 31 = some 36 := by
  refine ⟨by decide, finite_reachable _ _ (by decide), by decide⟩

private def late : Join 3 :=
  ⟨a, 0, pair 0 (packet 5 4 a 0 .query initial) 1 (packet 7 6 a 1 .query initial)⟩
private def lateACK : Completion 3 :=
  .applied (pair 0 (packet 10 9 a 0 .apply 4) 1 (packet 11 9 a 1 .apply 4))
private def afterUnknown : Join 3 :=
  ⟨readAlpha, 13, pair 0 (packet 15 14 readAlpha 0 .query emptyValue)
    1 (packet 17 16 readAlpha 1 .query emptyValue)⟩
private def delayedStart : List (Action 3) :=
  [.invoke a, .crash 0, .abandon a 0, .reopen 0 true (some [1]),
   .query a 0 0, .sample a 0 4 0 0 initial, .query a 0 1, .sample a 0 6 1 0 initial,
   .choose late allocation1, .dispatch late allocation1 8,
   .apply late allocation1 8 9 0 0 .confirmed, .apply late allocation1 8 9 1 0 .confirmed,
   .certify late allocation1 8 lateACK,
   .invoke readAlpha, .query readAlpha 13 0, .sample readAlpha 13 14 0 2 emptyValue,
   .query readAlpha 13 1, .sample readAlpha 13 16 1 2 emptyValue,
   .choose afterUnknown .read, .certify afterUnknown .read 18 .fast,
   .observe afterUnknown .read 18 .fast 19]

set_option maxRecDepth 8192 in
theorem timeout_before_first_query_can_leave_observable_write :
    Reachable config (events delayedStart) ∧
      Protocol.response (project (events delayedStart) alpha) 21 8 = none ∧
      Protocol.response (project (events delayedStart) alpha) 21 18 = some 20 ∧
      (afterUnknown.choice 0).entry = emptyValue ∧
      ¬ next (reads ++ [.choose aq allocation1, .crash 0, .reopen 0 true (some [1])])
        (.dispatch aq allocation1 10) := by
  refine ⟨finite_reachable _ _ (by decide), by decide⟩

private def oldSelected : List (Action 3) :=
  lostWrite.take 19 ++ [.apply aq allocation1 10 12 0 0 .uncertainOld]

set_option maxRecDepth 8192 in
theorem uncertain_old_frontier_is_also_reachable :
    Reachable config (events oldSelected) ∧ record (events oldSelected) 0 alpha 20 = initial ∧
      mode (events oldSelected) 0 20 = .quarantined ∧
      ¬ next oldSelected (.sample a 0 1 0 0 initial) := by
  exact ⟨finite_reachable _ _ (by decide), by decide⟩

private def capturedPage := recovered.take 40
private def oldPageAfterQuarantine : List (Action 3) :=
  capturedPage ++ [.quarantine 1, .offer alpha 23 1 2 emptyValue,
    .repair alpha 23 41 1 2 1 emptyValue .confirmed]

set_option maxRecDepth 8192 in
set_option maxHeartbeats 4000000 in
theorem earlier_page_survives_quarantine_not_restart :
    Reachable config (events oldPageAfterQuarantine) ∧
      record (events oldPageAfterQuarantine) 2 alpha 43 = tombstone ∧
      ¬ next (capturedPage ++ [.crash 1, .reopen 1 true (some [2])])
        (.offer alpha 23 1 2 emptyValue) ∧
      ¬ next (recovered.take 50) (.dispatch rq .read 48) := by
  exact ⟨finite_reachable _ _ (by decide), by decide⟩

end Knot.Store.Examples
