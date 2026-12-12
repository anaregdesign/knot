import StoreMachine

/-!
# Refinement of a multiplexed Store to one quorum register per exact key

Projection retains time indices, including for events on other keys. Hidden
publications can advance durable state without producing an ACK. Only a
client-observed success projects to a response; a server certificate does not.
-/

namespace Knot.Store

open Protocol (Votes)
open V0 (Key ReservationWindow)

def Action.project (k : Key) : Action n → Protocol.Event n
  | .invoke c => if c.key = k then .invoke c.owner c.request else .idle
  | .sample c b _ i _ e => if c.key = k then .sample b i e else .idle
  | .choose j a => if j.call.key = k then .select (j.choice a.round) else .idle
  | .apply j a p _ i _ f =>
    if j.call.key = k ∧ f.published then .apply p i (j.choice a.round).entry else .idle
  | .capture key source e => if key = k then .repairCapture source e else .idle
  | .repair key captured _ _ target _ e f =>
    if key = k ∧ f.published then .repairApply captured target e else .idle
  | .observe j _ p done _ => if j.call.key = k then .succeed p done.certificate else .idle
  | _ => .idle

def project (h : History n) (k : Key) : Protocol.Schedule n := fun t => (h t).project k

theorem delivery_refines (h : History n) (k : Key) (t : Nat) (i : Fin n) :
    Protocol.delivery (project h k) t i = incoming h i k t := by
  cases hx : h t <;> simp only [Protocol.delivery, project, hx, Action.project, incoming,
    Action.delivery] <;> try rfl
  case invoke c => by_cases key : c.key = k <;> simp [key]
  case sample c _ _ _ _ _ => by_cases key : c.key = k <;> simp [key]
  case choose j _ => by_cases key : j.call.key = k <;> simp [key]
  case capture key _ _ => by_cases same : key = k <;> simp [same]
  case observe j _ _ _ _ => by_cases key : j.call.key = k <;> simp [key]
  case apply j a p rpc peer auth f =>
    by_cases key : j.call.key = k <;> cases f <;>
      simp [key, Finish.published, eq_comm (a := i)]
  case repair key captured rpc source target auth e f =>
    by_cases same : key = k <;> cases f <;>
      simp [same, Finish.published, eq_comm (a := i)]

theorem durable_refines (h : History n) (k : Key) (i : Fin n) (t : Nat) :
    Protocol.durable (project h k) i t = record h i k t := by
  induction t with
  | zero => rfl
  | succ t ih =>
    unfold Protocol.durable at ih ⊢
    rw [replicaState, record, delivery_refines, ih]
    cases incoming h i k t
    · rfl
    · exact (settled_record_refines_install ..).symm

theorem delivery_does_not_change_other_keys {h : History n} {t : Nat} {d : Delivery n}
    (delivered : (h t).delivery = some d) (k : Key) (other : d.key ≠ k) (i : Fin n) :
    record h i k (t + 1) = record h i k t := by
  simp [record, incoming, delivered, other]

private theorem abstract_online (h : History n) (k : Key) (i : Fin n) (t : Nat) :
    Protocol.online (project h k) i t = true := by
  induction t with
  | zero => rfl
  | succ t ih =>
    rw [Protocol.online]
    cases hx : h t <;> simp only [project, hx, Action.project] <;> try exact ih
    case invoke c => by_cases key : c.key = k <;> simpa only [key, if_true, if_false] using ih
    case sample c _ _ _ _ _ => by_cases key : c.key = k <;> simpa only [key, if_true, if_false] using ih
    case choose j _ => by_cases key : j.call.key = k <;> simpa only [key, if_true, if_false] using ih
    case capture key _ _ => by_cases same : key = k <;> simpa only [same, if_true, if_false] using ih
    case observe j _ _ _ _ => by_cases key : j.call.key = k <;> simpa only [key, if_true, if_false] using ih
    case apply j a p rpc peer auth f =>
      by_cases deliver : j.call.key = k ∧ f.published = true <;> simpa [deliver] using ih
    case repair key captured rpc source target auth e f =>
      by_cases deliver : key = k ∧ f.published = true <;> simpa [deliver] using ih

private theorem no_abstract_timeout (h : History n) (k : Key) (t b : Nat) :
    Protocol.timedOut (project h k t) b = false := by
  cases hx : h t <;> simp only [project, hx, Action.project] <;>
    first | rfl | (split <;> rfl)

private theorem no_other_pick {h : History n} {k : Key} {b t : Nat}
    (noneYet : noEarlier h t (fun x => chosenFor x b)) :
    ∀ s : Fin t, Protocol.selectedFor (project h k s) b = false := by
  intro s
  have prev := noneYet s
  cases eq : h s <;> simp only [project, eq, Action.project] <;>
    try (first | rfl | (split <;> rfl))
  case choose j a =>
    split
    · simpa [eq, chosenFor, Protocol.selectedFor, Join.choice] using prev
    · rfl

private theorem choice_majority (h : History n) (t : Nat) (j : Join n)
    (ready : readyToChoose h t j) : Protocol.hasMajority j.ballot :=
  V0.v0_threshold_is_majority n _ ready.2.2.1

private theorem sample_precedes {cfg : Config} {h : History n} (run : Reachable cfg h)
    {c : Call n} {b stream s : Nat} {i : Fin n} {e : Entry}
    (sample : h s = .sample c b stream i c.owner e) :
    b < s ∧ h b = .invoke c ∧ record h i c.key s = e := by
  have sent := run s
  simp only [Step, sample] at sent
  have query := run stream
  simp only [Step, sent.2.1.2] at query
  exact ⟨Nat.lt_trans query.1.1.1 sent.2.1.1, query.1.1.2, sent.2.2.2⟩

private theorem choice_vote {cfg : Config} {h : History n} (run : Reachable cfg h)
    {j : Join n} {a : Allocation} {t : Nat} (vote : ∀ i, queryAnswer h j t i) (i : Fin n) :
    Protocol.validVote (project h j.call.key) (j.choice a.round) t i := by
  have checked := vote i
  cases replies : j.replies i with
  | none => simp [Protocol.validVote, Join.choice, Join.ballot, replies]
  | some ans =>
    simp only [queryAnswer, replies] at checked
    obtain ⟨start, _, _⟩ := sample_precedes run checked.2.2
    simp [Protocol.validVote, Join.choice, Join.ballot, replies, start, checked.2.1,
      project, checked.2.2, Action.project, Protocol.isSample]

private theorem dispatch_selection {cfg : Config} {h : History n} (run : Reachable cfg h)
    {j : Join n} {a : Allocation} {p stream t : Nat} {i auth : Fin n} {f : Finish}
    (delivered : h t = .apply j a p stream i auth f) :
    p < t ∧ h p = .choose j a := by
  have step := run t
  simp only [Step, delivered] at step
  have sent := run stream
  simp only [Step, step.2.1.2] at sent
  exact ⟨Nat.lt_trans sent.1.1 step.2.1.1, sent.1.2⟩

private theorem repair_capture {cfg : Config} {h : History n} (run : Reachable cfg h)
    {k : Key} {s stream t : Nat} {source target auth : Fin n} {e : Entry} {f : Finish}
    (delivered : h t = .repair k s stream source target auth e f) :
    s < t ∧ h s = .capture k source e ∧ source ≠ target := by
  have step := run t
  simp only [Step, delivered] at step
  have sent := run stream
  simp only [Step, step.2.1.2] at sent
  exact ⟨Nat.lt_trans sent.1.1 step.2.1.1, sent.1.2, sent.2.1⟩

private theorem certificate_bounds {cfg : Config} {h : History n} (run : Reachable cfg h)
    {j : Join n} {a : Allocation} {p issued t : Nat} {d : Completion n}
    (receipt : earlier h t issued (.certify j a p d)) :
    p < t ∧ h p = .choose j a ∧
      Protocol.validCertificate (project h j.call.key) (j.choice a.round) p t d.certificate := by
  have certified := run issued
  simp only [Step, receipt.2] at certified
  refine ⟨Nat.lt_trans certified.1.1 receipt.1, certified.1.2, ?_⟩
  have proof := certified.2.2.2
  cases d with
  | fast => exact proof
  | applied votes =>
    simp only [certification] at proof
    refine ⟨V0.v0_threshold_is_majority n _ proof.1, fun i => ?_⟩
    have ballot := proof.2 i
    cases value : votes i with
    | none => simp [Protocol.validReceipt, value]
    | some ans =>
      have applied : applyAnswer h j a p issued i ans := by simpa [value] using ballot
      have issuedAfter := Nat.lt_trans applied.2.1.1 receipt.1
      obtain ⟨pickBefore, _⟩ := dispatch_selection run applied.2.1.2
      simp [Protocol.validReceipt, value, pickBefore, issuedAfter,
        project, applied.2.1.2, Action.project, Finish.published, Protocol.isApply]

private theorem earlier_reply {cfg : Config} {h : History n} (run : Reachable cfg h)
    {k : Key} {p s : Nat} (reply : Protocol.replied (project h k s) p = true) :
    ∃ j a d issued, h s = .observe j a p d issued ∧ h p = .choose j a ∧ j.call.key = k := by
  cases hx : h s <;> simp only [project, hx, Action.project] at reply <;>
    try (first | contradiction | (split at reply <;> contradiction))
  case observe j a pick d issued =>
    split at reply
    next key =>
      have eq : pick = p := by simpa [Protocol.replied] using reply
      subst pick
      have step := run s
      simp only [Step, hx] at step
      exact ⟨j, a, d, issued, rfl, (certificate_bounds run step.1).2.1, key⟩
    next => contradiction

private theorem no_duplicate_reply {cfg : Config} {h : History n} (run : Reachable cfg h)
    {j : Join n} {a : Allocation} {k : Key} {p t : Nat}
    (selected : h p = .choose j a) (notEnded : noEarlier h t (fun x => endedFor x j.start)) :
    ∀ s : Fin t, Protocol.replied (project h k s) p = false := by
  intro s
  cases yes : Protocol.replied (project h k s) p
  · rfl
  · obtain ⟨other, a', done, issued, obs, picked, _⟩ := earlier_reply run yes
    rw [selected] at picked
    cases picked
    simpa [obs, endedFor] using notEnded s

private theorem projected_reservation_step (h : History n) (k : Key) (i : Fin n) (t : Nat) :
    Protocol.reservation (project h k) i (t + 1) =
      match h t with
      | .choose j a =>
        if j.call.key = k ∧ j.call.owner = i ∧ j.call.request.kind = .write then
          max a.round (Protocol.reservation (project h k) i t)
        else Protocol.reservation (project h k) i t
      | _ => Protocol.reservation (project h k) i t := by
  rw [Protocol.reservation]
  cases hx : h t <;> simp only [project, hx, Action.project] <;> try rfl
  case invoke c => by_cases key : c.key = k <;> simp [key]
  case sample c _ _ _ _ _ => by_cases key : c.key = k <;> simp [key]
  case capture key _ _ => by_cases same : key = k <;> simp [same]
  case observe j _ _ _ _ => by_cases key : j.call.key = k <;> simp [key]
  case apply j a p rpc peer auth f =>
    by_cases deliver : j.call.key = k ∧ f.published = true <;> simp [deliver]
  case repair key captured rpc source target auth e f =>
    by_cases deliver : key = k ∧ f.published = true <;> simp [deliver]
  case choose j a =>
    by_cases key : j.call.key = k <;> simp [key, Join.choice]

private theorem window_invariant {cfg : Config} {h : History n} (run : Reachable cfg h)
    (size : n ≤ 31) (k : Key) (i : Fin n) (t : Nat) :
    let w := window h i k t
    Protocol.reservation (project h k) i t ≤ w.lastIssued ∧
      w.lastIssued ≤ w.ceiling ∧ orderTag i w.ceiling ≤ V0.tagLimit := by
  induction t with
  | zero =>
    have member := i.isLt
    simp only [window, Protocol.reservation, orderTag, Nat.zero_mul, Nat.zero_add, true_and,
      Nat.le_refl]
    have capacity : 31 ≤ V0.tagLimit := by decide
    omega
  | succ t ih =>
    have step := run t
    rw [projected_reservation_step]
    cases hx : h t <;>
      simp only [Step, hx] at step <;>
      simp [window, updateWindow, hx, Action.replacement, Action.refill] <;> try exact ih
    case choose j a =>
      cases a with
      | read =>
        have read := step.2
        by_cases key : j.call.key = k <;>
          simp [key, allocation, Allocation.round] at read ⊢ <;>
          simp_all
      | write got confirmed next =>
        simp only [allocation] at step
        by_cases key : j.call.key = k <;> by_cases owner : j.call.owner = i <;>
          simp [key, owner, Allocation.round, step.2.1] <;> try exact ih
        rw [key, owner] at step
        have claimed := (V0.confirmed_window_requires_storage _ _ _ _ _ _ step.2.2.2).2
        have facts := V0.claimed_window_is_fresh _ _ _ _ ih.2.1 ih.2.2 confirmed claimed
        have prior := Nat.le_trans ih.1 (Nat.le_of_lt facts.1)
        exact ⟨by omega, facts.2.2.1, facts.2.2.2.2⟩
    case reserveError j f attempt =>
      by_cases pub : f.published <;> by_cases key : j.call.key = k <;>
        by_cases owner : j.call.owner = i <;> simp [pub, key, owner] <;> try exact ih
      rw [key, owner] at step
      have facts := V0.claimed_window_is_fresh _ _ _ _ ih.2.1 ih.2.2 true step.2.2.2.2.2
      exact ⟨ih.1, Nat.le_trans ih.2.1 facts.2.2.2.1, facts.2.2.2.2⟩

private theorem allocated_reservation {cfg : Config} {h : History n} (run : Reachable cfg h)
    (size : n ≤ 31) {j : Join n} {a : Allocation} {t : Nat} (choice : h t = .choose j a) :
    Protocol.validReservation (project h j.call.key) V0.tagLimit t (j.choice a.round) := by
  have step := run t
  simp only [Step, choice] at step
  cases a with
  | read =>
    have onlyRead := step.2
    simp [allocation] at onlyRead
    simp [Protocol.validReservation, Join.choice, onlyRead]
  | write got confirmed next =>
    have ⟨prior, covered, _⟩ := window_invariant run size j.call.key j.call.owner t
    have claim := step.2.2.2
    have pick : project h j.call.key t = .select (j.choice next.lastIssued) := by
      simp [project, choice, Action.project, Allocation.round]
    exact (V0.reservation_window_refines _ _ (j.choice next.lastIssued) _ _ _ _
      prior covered claim rfl pick step.2.1).1

theorem projection_accepted {cfg : Config} {h : History n} (run : Reachable cfg h)
    (size : n ≤ 31) (k : Key) : Protocol.Accepted (project h k) V0.tagLimit := by
  intro t
  have step := run t
  cases hx : h t <;> try solve
    | simp [Protocol.ValidAt, project, hx, Action.project]
  case invoke c =>
    by_cases key : c.key = k <;>
      simp [Protocol.ValidAt, project, hx, Action.project, key, abstract_online]
  case sample c b stream peer auth e =>
    by_cases key : c.key = k
    · subst k
      simp only [Step, hx] at step
      have sample := hx
      rw [step.1] at sample
      obtain ⟨after, call, snapshot⟩ := sample_precedes run sample
      have p : project h c.key t = .sample b peer e := by simp [project, hx, Action.project]
      simp [Protocol.ValidAt, p, after, show project h c.key b = .invoke c.owner c.request by
        simp [project, call, Action.project], Protocol.isRequest, abstract_online, durable_refines, snapshot]
    · simp [Protocol.ValidAt, project, hx, Action.project, key]
  case choose j a =>
    by_cases key : j.call.key = k
    · subst k
      simp only [Step, hx] at step
      have ready := step.1
      have pick : project h j.call.key t = .select (j.choice a.round) := by
        simp [project, hx, Action.project]
      simp only [Protocol.ValidAt, pick]
      refine ⟨ready.1.1.1, ?_, abstract_online .., no_other_pick ready.2.1,
        choice_majority h t j ready, choice_vote run ready.2.2.2.1, allocated_reservation run size hx⟩
      simp [project, ready.1.1.2, Action.project, Join.choice, Protocol.isInvoke]
    · simp [Protocol.ValidAt, project, hx, Action.project, key]
  case apply j a p rpc peer auth f =>
    by_cases deliver : j.call.key = k ∧ f.published = true
    · obtain ⟨rfl, pub⟩ := deliver
      obtain ⟨before, selected⟩ := dispatch_selection run hx
      have here : project h j.call.key t = .apply p peer (j.choice a.round).entry := by
        simp [project, hx, Action.project, pub]
      simp [Protocol.ValidAt, here, before, abstract_online, Protocol.carries, Protocol.selected,
        show project h j.call.key p = .select (j.choice a.round) by simp [project, selected, Action.project]]
    · simp [Protocol.ValidAt, project, hx, Action.project, deliver]
  case capture key i e =>
    by_cases same : key = k
    · subst k
      simp only [Step, hx] at step
      have here : project h key t = .repairCapture i e := by simp [project, hx, Action.project]
      simp [Protocol.ValidAt, here, abstract_online, durable_refines, step.2.1]
    · simp [Protocol.ValidAt, project, hx, Action.project, same]
  case repair key captured rpc source target auth e f =>
    by_cases deliver : key = k ∧ f.published = true
    · obtain ⟨rfl, pub⟩ := deliver
      obtain ⟨before, copied, other⟩ := repair_capture run hx
      have here : project h key t = .repairApply captured target e := by
        simp [project, hx, Action.project, pub]
      simp [Protocol.ValidAt, here, before, abstract_online, Protocol.isSent, other,
        show project h key captured = .repairCapture source e by simp [project, copied, Action.project]]
    · simp [Protocol.ValidAt, project, hx, Action.project, deliver]
  case observe j a p done issued =>
    by_cases key : j.call.key = k
    · subst k
      simp only [Step, hx] at step
      obtain ⟨before, selected, cert⟩ := certificate_bounds run step.1
      have pick : project h j.call.key p = .select (j.choice a.round) := by
        simp [project, selected, Action.project]
      have here : project h j.call.key t = .succeed p done.certificate := by
        simp [project, hx, Action.project]
      simp only [Protocol.ValidAt, here, pick, Protocol.selected]
      exact ⟨before, no_duplicate_reply run selected step.2, abstract_online ..,
        fun s => no_abstract_timeout h j.call.key s j.start, cert⟩
    · simp [Protocol.ValidAt, project, hx, Action.project, key]

theorem matched_query_uses_original_stream {cfg : Config} {h : History n}
    (run : Reachable cfg h) {t b : Nat} {j : Join n} {c : Call n}
    {i slot : Fin n} {answer : Answer n Entry}
    (chosen : queryAnswer h j t i) (reply : j.replies i = some answer)
    (original : h answer.stream = .query c b slot) :
    j.call = c ∧ j.start = b ∧ i = slot := by
  simp only [queryAnswer, reply] at chosen
  have sample := run answer.produced
  simp only [Step, chosen.2.2] at sample
  have exactQuery := sample.2.1.2.symm.trans original
  cases exactQuery
  exact ⟨rfl, rfl, rfl⟩

theorem wrong_phase_cannot_bind {answer : Answer n α} {c : Call n} {i : Fin n}
    {rpc : Nat} {phase : V0.Phase} (wrong : answer.wire.phase ≠ phase) :
    ¬ answer.bound c i rpc phase := by
  intro bound
  exact wrong (V0.checked_receipt_binding _ _ _ _ _ bound.2).2.2.2.2

theorem observed_success_iff_response {cfg : Config} {h : History n} (run : Reachable cfg h)
    (k : Key) (p t stop : Nat) :
    Protocol.response (project h k) stop p = some t ↔
      t < stop ∧ ∃ j a done issued, h t = .observe j a p done issued ∧ j.call.key = k := by
  rw [Protocol.response, List.find?_eq_some_iff_getElem]
  simp only [List.length_range, List.getElem_range]
  constructor
  · rintro ⟨reply, i, bound, rfl, _⟩
    obtain ⟨j, a, done, issued, observed, _, key⟩ := earlier_reply run reply
    exact ⟨bound, j, a, done, issued, observed, key⟩
  · rintro ⟨bound, j, a, done, issued, observed, key⟩
    have step := run t
    simp only [Step, observed] at step
    have pick := (certificate_bounds run step.1).2.1
    refine ⟨?_, t, bound, rfl, fun s before => ?_⟩
    · simp only [project, Action.project, observed, key, if_true, Protocol.replied,
        Nat.beq_eq_true_eq]
    · have none := no_duplicate_reply run pick step.2 (k := k) ⟨s, before⟩
      change Protocol.replied (project h k s) p = false at none
      rw [none]
      rfl

theorem abandonment_cannot_be_followed_by_observed_success {cfg : Config} {h : History n}
    (run : Reachable cfg h) {t s : Nat} {j : Join n} {a : Allocation}
    {p issued : Nat} {d : Completion n} (after : s < t)
    (abandoned : h s = .abandon j.call j.start)
    (observed : h t = .observe j a p d issued) : False := by
  have step := run t
  simp only [Step, observed] at step
  simpa [abandoned, endedFor] using step.2 ⟨s, after⟩

theorem rejected_never_dispatched {cfg : Config} {h : History n} (run : Reachable cfg h)
    {b s t p : Nat} {c : Call n} {j : Join n} {a : Allocation}
    (start : j.start = b) (rejected : h s = .reject c b) (dispatched : h t = .dispatch j a p) :
    False := by
  rcases Nat.lt_trichotomy s t with before | rfl | after
  · have step := run t
    simp only [Step, dispatched] at step
    have closed := step.2.1.2.2.1 ⟨s, before⟩
    simp [rejected, rejectedFor, start] at closed
  · rw [rejected] at dispatched
    contradiction
  · have step := run s
    simp only [Step, rejected] at step
    have closed := step.2.2.1 ⟨t, after⟩
    simp [dispatched, dispatchedFor, start] at closed

theorem observed_rejection_never_dispatched {cfg : Config} {h : History n}
    (run : Reachable cfg h) {b s issued t p : Nat} {c : Call n} {j : Join n} {a : Allocation}
    (start : j.start = b) (rejected : h s = .seeRejection c b issued)
    (dispatched : h t = .dispatch j a p) : False := by
  have step := run s
  simp only [Step, rejected] at step
  exact rejected_never_dispatched run start step.1.2 dispatched

theorem observed_rejection_cannot_apply {cfg : Config} {h : History n} (run : Reachable cfg h)
    {b s issued t p rpc : Nat} {c : Call n} {j : Join n} {a : Allocation}
    {i auth : Fin n} {finish : Finish} (start : j.start = b)
    (rejected : h s = .seeRejection c b issued)
    (delivered : h t = .apply j a p rpc i auth finish) : False := by
  have step := run t
  simp only [Step, delivered] at step
  exact observed_rejection_never_dispatched run start rejected step.2.1.2

theorem abandoned_selection_has_no_response {cfg : Config} {h : History n}
    (run : Reachable cfg h) {s p stop : Nat} {j : Join n} {a : Allocation}
    (selected : h p = .choose j a) (abandoned : h s = .abandon j.call j.start) :
    Protocol.response (project h j.call.key) stop p = none := by
  cases response : Protocol.response (project h j.call.key) stop p with
  | none => rfl
  | some t =>
    obtain ⟨_, j', a', done, issued, observed, _⟩ :=
      (observed_success_iff_response run _ p t stop).mp response
    have observedStep := run t
    simp only [Step, observed] at observedStep
    have picked := (certificate_bounds run observedStep.1).2.1
    rw [selected] at picked
    cases picked
    exfalso
    rcases Nat.lt_trichotomy s t with before | rfl | after
    · exact abandonment_cannot_be_followed_by_observed_success run before abandoned observed
    · rw [abandoned] at observed
      contradiction
    · have abandonedStep := run s
      simp only [Step, abandoned] at abandonedStep
      have notEnded := abandonedStep.2 ⟨t, after⟩
      simp [endedFor, observed] at notEnded

theorem uncertain_cannot_supply_ack {h : History n} {j : Join n} {a : Allocation}
    {p rpc s t : Nat} {i : Fin n} {f : Finish} {r : Answer n Nat}
    (stamp : r.produced = s) (errored : f ≠ .confirmed)
    (delivered : h s = .apply j a p rpc i j.call.owner f) :
    ¬ applyAnswer h j a p t i r := by
  intro answer
  have confirmed := answer.2.1.2
  rw [stamp, delivered] at confirmed
  cases confirmed
  exact errored rfl

theorem matched_ack_durable {h : History n} {j : Join n} {a : Allocation} {p t : Nat}
    {i : Fin n} {r : Answer n Nat} (answer : applyAnswer h j a p t i r) :
    (record h i j.call.key (r.produced + 1)).tag = r.payload ∧
      (j.choice a.round).entry.tag ≤ r.payload := by
  have received := answer.2.1.2
  have installed := answer.2.2.1
  refine ⟨?_, answer.2.2.2⟩
  rw [installed]
  simp [record, incoming, received, Action.delivery, Finish.published]

theorem failed_apply_selects_quarantined_frontier {cfg : Config} {h : History n}
    (run : Reachable cfg h) {t p rpc : Nat} {j : Join n} {a : Allocation} {i auth : Fin n}
    {f : Finish} (delivered : h t = .apply j a p rpc i auth f)
    (failed : f.report ≠ .success) :
    mode h i (t + 1) = .quarantined ∧
      record h i j.call.key (t + 1) =
        if f.published then (j.choice a.round).entry else record h i j.call.key t := by
  have noAck : f.confirmedAck = false := by simp [put_ack_uses_return_not_frontier, failed]
  have step := run t
  simp only [Step, delivered] at step
  have greater := step.2.2.2.2 (by simp [noAck])
  refine ⟨by simp [mode, delivered, Action.disabled, noAck], ?_⟩
  by_cases selected : f.published = true
  · simp [record, incoming, delivered, Action.delivery, selected, settledRecord, placement, greater]
  · simp [record, incoming, delivered, Action.delivery, selected]

theorem failed_refill_never_issues {h : History n} {t : Nat} {j : Join n}
    {f : Finish} {candidate : ReservationWindow} (event : h t = .reserveError j f candidate) :
    let before := window h j.call.owner j.call.key t
    let after := window h j.call.owner j.call.key (t + 1)
    after.lastIssued = before.lastIssued ∧ after.retained = false ∧
      after.ceiling = if f.published then candidate.ceiling else before.ceiling := by
  have cleared : discard (.reserveError j f candidate) j.call.owner j.call.key = true := by
    change (decide ((some j.call.owner : Option (Fin n)) = some j.call.owner) || false) = true
    rw [Bool.or_false, decide_eq_true rfl]
  cases published : f.published <;>
    simp only [window, updateWindow, event, Action.replacement, Action.refill, published,
      Bool.false_eq_true, if_false, if_true, and_self, cleared, Bool.not_true, Bool.and_false]

theorem recognized_reopen_preserves_frontier {cfg : Config} {h : History n} (run : Reachable cfg h)
    {i : Fin n} {t : Nat} {valid : Bool} {marker : Option V0.Bytes}
    (opened : h t = .reopen i valid marker) (k : Key) :
    valid = true ∧ marker = some (cfg.marker i.val) ∧ mode h i (t + 1) = .ready ∧
      record h i k (t + 1) = record h i k t ∧
      (window h i k (t + 1)).ceiling = (window h i k t).ceiling := by
  have step := run t
  simp only [Step, opened] at step
  obtain ⟨valid, marker⟩ := V0.reopen_checks_marker _ _ _ step.2
  refine ⟨valid, marker, ?_, ?_, ?_⟩
  · simp [mode, opened, Action.disabled]
  · simp [record, incoming, opened, Action.delivery]
  · simp [window, updateWindow, opened, Action.replacement, Action.refill]

theorem repair_does_not_change_ceilings {h : History n} {k : Key} {s rpc t : Nat}
    {source peer auth : Fin n} {e : Entry} {f : Finish}
    (delivered : h t = .repair k s rpc source peer auth e f) (i : Fin n) (key : Key) :
    (window h i key (t + 1)).ceiling = (window h i key t).ceiling := by
  simp [window, updateWindow, delivered, Action.replacement, Action.refill]

theorem same_key_same_tag {cfg : Config} {h : History n} (run : Reachable cfg h)
    (size : n ≤ 31) (k : Key) (i j : Fin n) (s t : Nat)
    (tag : (record h i k s).tag = (record h j k t).tag) :
    record h i k s = record h j k t := by
  have valid := projection_accepted run size k
  rw [← durable_refines h k i s, ← durable_refines h k j t] at tag ⊢
  exact Protocol.same_origin_tag valid ((Protocol.provenance valid s).1 i)
    ((Protocol.provenance valid t).1 j) tag

def projectLog (xs : List (Action n)) (k : Key) : List (Protocol.Event n) :=
  xs.map (Action.project k)

theorem project_log (xs : List (Action n)) (k : Key) :
    Protocol.events (projectLog xs k) = project (events xs) k := by
  funext t
  simp only [projectLog, Protocol.events, project, events, List.getElem?_map]
  cases xs[t]? <;> rfl

/-- Every finite reachable multiplexed history has a legal real-time sequential
    completion for each exact key, with responses only at the observation step. -/
theorem multiplexed_linearizes (cfg : Config) (xs : List (Action n)) (first : Fin n)
    (size : n ≤ 31) (run : Reachable cfg (events xs)) (k : Key) :
    let log := projectLog xs k
    let accepted : Protocol.Accepted (Protocol.events log) V0.tagLimit :=
      project_log xs k ▸ projection_accepted run size k
    let r := Protocol.toRun log V0.tagLimit first accepted
    ∃ seq : List (Fin log.length), (∀ o, o ∈ seq ↔ r.Kept o) ∧ seq.Pairwise r.Before ∧
      (∀ a b t, (r.op a).response = some t → t < (r.op b).start → r.Before a b) ∧
      (∀ o, o ∈ seq → (r.op o).kind = .read → r.LegalRead o) :=
  Protocol.accepted_log_linearizes _ _ _ _

end Knot.Store
