import V0Contracts

/-!
# Multiplexed Store transitions

History indices name immutable local records or authenticated RPCs. They
are proof instrumentation, not wire fields or a database-wide log. The
following guards use the concrete facts of a step, not `Protocol.ValidAt`.
-/

namespace Knot.Store

open Protocol (Request Votes)
open V0 (Key Bytes Receipt Phase ReservationWindow)

/-- Local engine results for a serialized publication of one replacement.
    A committed error or uncertain frontier is not confirmation to its caller.
    The selected old/new branch is hidden until a recognized reopen. -/
inductive Finish where
  | confirmed
  | notApplied
  | committedError
  | uncertainOld
  | uncertainNew
  deriving DecidableEq

def Finish.published : Finish → Bool
  | .confirmed | .committedError | .uncertainNew => true
  | _ => false

def Finish.confirmedAck (f : Finish) : Bool := f == .confirmed

inductive EngineReport where
  | success
  | notApplied
  | committedError
  | unknown
  deriving DecidableEq

/-- The selected old/new branch of an uncertain Tarp publication is not
    available to the caller of Put. -/
def Finish.report : Finish → EngineReport
  | .confirmed => .success
  | .notApplied => .notApplied
  | .committedError => .committedError
  | .uncertainOld | .uncertainNew => .unknown

theorem put_ack_uses_return_not_frontier (f : Finish) :
    f.confirmedAck = decide (f.report = .success) := by
  cases f <;> rfl

inductive Placement where
  | replace
  | retain
  | conflict
  deriving DecidableEq

def placement (old offered : Entry) : Placement :=
  if old.tag < offered.tag then .replace
  else if old.tag = offered.tag ∧ old ≠ offered then .conflict else .retain

/-- Tarp's primitive is assignment of the supplied whole record. Only Knot's
    guarded compare asks it to publish a replacement. -/
def settledRecord (old offered : Entry) : Entry :=
  match placement old offered with
  | .replace => offered
  | .retain | .conflict => old

theorem settled_record_refines_install (old offered : Entry) :
    settledRecord old offered = install old offered := by
  by_cases larger : old.tag < offered.tag
  · simp [settledRecord, placement, install, larger]
  · by_cases clashing : old.tag = offered.tag ∧ old ≠ offered <;>
      simp [settledRecord, placement, install, larger, clashing]

inductive Mode where
  | ready
  | quarantined
  | stopped
  deriving DecidableEq

structure Call (n : Nat) where
  key : Key
  owner : Fin n
  request : Request
  nonce : Nat
  deriving DecidableEq

structure Answer (n : Nat) (α : Type) where
  produced : Nat
  stream : Nat
  wire : Receipt n
  payload : α
  deriving DecidableEq

instance [DecidableEq α] : DecidableEq (Votes n α) := fun a b =>
  if h : ∀ i, a i = b i then isTrue (funext h)
  else isFalse (fun eq => h fun i => congrFun eq i)

def Answer.bound (a : Answer n α) (c : Call n) (i : Fin n)
    (rpc : Nat) (phase : Phase) : Prop :=
  a.stream = rpc ∧ V0.checkedReceipt a.wire i c.owner c.nonce phase = true

instance (a : Answer n α) (c : Call n) (i : Fin n) (rpc : Nat) (p : Phase) :
    Decidable (a.bound c i rpc p) := inferInstanceAs (Decidable (_ ∧ _))

structure Join (n : Nat) where
  call : Call n
  start : Nat
  replies : Votes n (Answer n Entry)
  deriving DecidableEq

def Join.ballot (j : Join n) : Votes n (Nat × Entry) :=
  fun i => (j.replies i).map fun a => (a.produced, a.payload)

def Join.choice (j : Join n) (round : Nat) : Protocol.Choice n :=
  ⟨j.start, j.call.owner, j.call.request, j.ballot, round⟩

inductive Allocation where
  | read
  | write (ceilingRead : Nat) (published : Bool) (next : ReservationWindow)
  deriving DecidableEq

def Allocation.round : Allocation → Nat
  | .read => 0
  | .write _ _ w => w.lastIssued

inductive Completion (n : Nat) where
  | fast
  | applied (replies : Votes n (Answer n Nat))
  deriving DecidableEq

def Completion.certificate : Completion n → Protocol.Certificate n
  | .fast => .fast
  | .applied replies => .applied fun i => (replies i).map Answer.produced

inductive Action (n : Nat) where
  | idle
  | invoke (c : Call n)
  | query (c : Call n) (start : Nat) (target : Fin n)
  | sample (c : Call n) (start stream : Nat) (peer authenticatedSender : Fin n) (e : Entry)
  | choose (j : Join n) (a : Allocation)
  | reserveError (j : Join n) (f : Finish) (attempt : ReservationWindow)
  | dispatch (j : Join n) (a : Allocation) (pick : Nat)
  | apply (j : Join n) (a : Allocation) (pick stream : Nat) (peer authenticatedSender : Fin n)
      (f : Finish)
  | capture (key : Key) (source : Fin n) (e : Entry)
  | offer (key : Key) (captured : Nat) (source target : Fin n) (e : Entry)
  | repair (key : Key) (captured stream : Nat) (source target authenticatedSender : Fin n)
      (e : Entry) (f : Finish)
  | certify (j : Join n) (a : Allocation) (pick : Nat) (done : Completion n)
  | observe (j : Join n) (a : Allocation) (pick : Nat) (done : Completion n) (issued : Nat)
  | reject (c : Call n) (start : Nat)
  | seeRejection (c : Call n) (start issued : Nat)
  | abandon (c : Call n) (start : Nat)
  | evict (k : Key) (peer : Fin n)
  | quarantine (peer : Fin n)
  | crash (peer : Fin n)
  | reopen (peer : Fin n) (validated : Bool) (marker : Option Bytes)
  deriving DecidableEq

abbrev History (n : Nat) := Nat → Action n

structure Config where
  marker : Nat → Bytes

def Action.disabled : Action n → Option (Fin n × Mode)
  | .quarantine i => some (i, .quarantined)
  | .crash i => some (i, .stopped)
  | .apply _ _ _ _ i _ f | .repair _ _ _ _ i _ _ f =>
    if f.confirmedAck then none else some (i, .quarantined)
  | .reserveError j _ _ => some (j.call.owner, .quarantined)
  | _ => none

def mode (h : History n) (i : Fin n) : Nat → Mode
  | 0 => .ready
  | t + 1 =>
    match (h t).disabled, h t with
    | some (peer, next), _ => if peer = i then next else mode h i t
    | none, .reopen peer _ _ => if peer = i then .ready else mode h i t
    | _, _ => mode h i t

structure Delivery (n : Nat) where
  key : Key
  target : Fin n
  entry : Entry
  deriving DecidableEq

def Action.delivery : Action n → Option (Delivery n)
  | .apply j a _ _ i _ f =>
    if f.published then some ⟨j.call.key, i, (j.choice a.round).entry⟩ else none
  | .repair k _ _ _ i _ e f => if f.published then some ⟨k, i, e⟩ else none
  | _ => none

def incoming (h : History n) (i : Fin n) (k : Key) (t : Nat) : Option Entry := do
  let d ← (h t).delivery
  if d.key = k ∧ d.target = i then some d.entry else none

def record (h : History n) (i : Fin n) (k : Key) : Nat → Entry
  | 0 => initial
  | t + 1 =>
    (incoming h i k t).elim (record h i k t) (settledRecord (record h i k t))

def Action.replacement : Action n → Option (Key × Fin n × ReservationWindow)
  | .choose j (.write _ _ w) => some (j.call.key, j.call.owner, w)
  | _ => none

def Action.refill : Action n → Option (Key × Fin n × Nat)
  | .reserveError j f w =>
    if f.published then some (j.call.key, j.call.owner, w.ceiling) else none
  | _ => none

def discard (x : Action n) (i : Fin n) (k : Key) : Bool :=
  decide (x.disabled.map Prod.fst = some i) ||
    (match x with | .evict key peer => decide (key = k ∧ peer = i) | _ => false)

def updateWindow (x : Action n) (i : Fin n) (k : Key) (w : ReservationWindow) :
    ReservationWindow :=
  match x.replacement with
  | some (key, owner, next) => if key = k ∧ owner = i then next else w
  | none =>
    let c := match x.refill with
      | some (key, owner, ceiling) => if key = k ∧ owner = i then ceiling else w.ceiling
      | none => w.ceiling
    ⟨w.lastIssued, c, w.retained && !discard x i k⟩

def window (h : History n) (i : Fin n) (k : Key) : Nat → ReservationWindow
  | 0 => ⟨0, 0, false⟩
  | t + 1 => updateWindow (h t) i k (window h i k t)

def chosenFor (x : Action n) (b : Nat) : Bool :=
  match x with | .choose j _ => decide (j.start = b) | _ => false

def dispatchedFor (x : Action n) (b : Nat) : Bool :=
  match x with | .dispatch j _ _ => decide (j.start = b) | _ => false

def rejectedFor (x : Action n) (b : Nat) : Bool :=
  match x with | .reject _ start => decide (start = b) | _ => false

def endedFor (x : Action n) (b : Nat) : Bool :=
  match x with
  | .observe j .. => decide (j.start = b)
  | .abandon _ start | .seeRejection _ start _ => decide (start = b)
  | _ => false

def certifiedFor (x : Action n) (b : Nat) : Bool :=
  match x with | .certify j .. => decide (j.start = b) | _ => false

def queriedFor (x : Action n) (b : Nat) : Bool :=
  match x with | .query _ start _ => decide (start = b) | _ => false

def earlier (h : History n) (t s : Nat) (x : Action n) : Prop := s < t ∧ h s = x

instance (h : History n) (t s : Nat) (x : Action n) : Decidable (earlier h t s x) :=
  inferInstanceAs (Decidable (_ ∧ _))

def noEarlier (h : History n) (t : Nat) (closed : Action n → Bool) : Prop :=
  ∀ s : Fin t, closed (h s) = false

instance (h : History n) (t : Nat) (closed : Action n → Bool) :
    Decidable (noEarlier h t closed) := inferInstanceAs (Decidable (∀ s : Fin t, closed (h s) = false))

def sameIncarnation (h : History n) (b t : Nat) (i : Fin n) : Prop :=
  ∀ s : Fin t, b ≤ s.val → h s ≠ .crash i

instance (h : History n) (b t : Nat) (i : Fin n) : Decidable (sameIncarnation h b t i) := by
  unfold sameIncarnation
  infer_instance

def liveCall (h : History n) (t : Nat) (c : Call n) (b : Nat) : Prop :=
  earlier h t b (.invoke c) ∧ mode h c.owner t ≠ .stopped ∧
    noEarlier h t (fun x => rejectedFor x b) ∧
    (∀ crash : Fin t, h crash = .crash c.owner → noEarlier h crash.val (fun x => queriedFor x b))

instance (h : History n) (t : Nat) (c : Call n) (b : Nat) :
    Decidable (liveCall h t c b) :=
  inferInstanceAs (Decidable (_ ∧ _ ∧ _ ∧ _))

def queryAnswer (h : History n) (j : Join n) (t : Nat) (i : Fin n) : Prop :=
  match j.replies i with
  | none => True
  | some a => a.bound j.call i a.stream .query ∧
      earlier h t a.produced (.sample j.call j.start a.stream i j.call.owner a.payload)

instance (h : History n) (j : Join n) (t : Nat) (i : Fin n) :
    Decidable (queryAnswer h j t i) := by
  unfold queryAnswer
  split <;> infer_instance

def slots (v : Votes n α) : Nat :=
  ((List.finRange n).filter fun i => (v i).isSome).length

def Join.consistent (j : Join n) : Prop :=
  ∀ i l, ((j.replies i).map Answer.payload).all fun e =>
    ((j.replies l).map Answer.payload).all fun f => e.tag != f.tag || e == f

instance (j : Join n) : Decidable j.consistent := by
  unfold Join.consistent
  infer_instance

def readyToChoose (h : History n) (t : Nat) (j : Join n) : Prop :=
  liveCall h t j.call j.start ∧ noEarlier h t (fun x => chosenFor x j.start) ∧
    V0.threshold n ≤ slots j.ballot ∧ (∀ i, queryAnswer h j t i) ∧ j.consistent

instance (h : History n) (t : Nat) (j : Join n) : Decidable (readyToChoose h t j) :=
  inferInstanceAs (Decidable (_ ∧ _ ∧ _ ∧ (∀ i : Fin n, queryAnswer h j t i) ∧ _))

def allocation (h : History n) (t : Nat) (j : Join n) : Allocation → Prop
  | .read => j.call.request.kind = .read
  | .write got confirmed next =>
    j.call.request.kind = .write ∧ mode h j.call.owner t = .ready ∧
      V0.claimConfirmedWindow j.call.owner (j.choice 0).best.tag
        (window h j.call.owner j.call.key t) (some got) confirmed = some next

instance (h : History n) (t : Nat) (j : Join n) (a : Allocation) :
    Decidable (allocation h t j a) := by
  cases a <;> unfold allocation <;> infer_instance

def compatible (old incoming : Entry) : Prop := placement old incoming ≠ .conflict

instance (e f : Entry) : Decidable (compatible e f) := inferInstanceAs (Decidable (_ ≠ _))

def applyAnswer (h : History n) (j : Join n) (a : Allocation) (p t : Nat)
    (i : Fin n) (r : Answer n Nat) : Prop :=
  let e := (j.choice a.round).entry
  r.bound j.call i r.stream .apply ∧
    earlier h t r.produced (.apply j a p r.stream i j.call.owner .confirmed) ∧
    r.payload = (settledRecord (record h i j.call.key r.produced) e).tag ∧ e.tag ≤ r.payload

instance (h : History n) (j : Join n) (a : Allocation) (p t : Nat)
    (i : Fin n) (r : Answer n Nat) : Decidable (applyAnswer h j a p t i r) :=
  inferInstanceAs (Decidable (_ ∧ _ ∧ _ ∧ _))

def certification (h : History n) (j : Join n) (a : Allocation) (p t : Nat) :
    Completion n → Prop
  | .fast =>
    j.call.request.kind = .read ∧
      ∀ i, ((j.ballot i).map fun v => v.2.tag).all (· == (j.choice a.round).best.tag) = true
  | .applied votes =>
    V0.threshold n ≤ slots (fun i => (votes i).map Answer.produced) ∧
      ∀ i, (votes i).all fun r => decide (applyAnswer h j a p t i r)

instance (h : History n) (j : Join n) (a : Allocation) (p t : Nat) (d : Completion n) :
    Decidable (certification h j a p t d) := by
  cases d <;> unfold certification <;> infer_instance

def requestBounds (r : Request) : Prop :=
  match r with | .get | .mutate none => True | .mutate (some v) => v.length ≤ V0.valueLimit

instance (r : Request) : Decidable (requestBounds r) := by
  unfold requestBounds
  split <;> infer_instance

def Step (cfg : Config) (h : History n) (t : Nat) : Prop :=
  match h t with
  | .idle | .evict .. | .crash _ => True
  | .quarantine i => mode h i t ≠ .stopped
  | .reopen i validated marker =>
    mode h i t = .stopped ∧ V0.reopenAllowed validated marker (cfg.marker i.val) = true
  | .invoke c =>
    c.key.withinBounds ∧ requestBounds c.request ∧ c.nonce < 2 ^ 128
  | .query c b _ => liveCall h t c b ∧ noEarlier h t (fun x => chosenFor x b)
  | .sample c b stream i auth e =>
    auth = c.owner ∧ earlier h t stream (.query c b i) ∧
      mode h i t = .ready ∧ record h i c.key t = e
  | .choose j a => readyToChoose h t j ∧ allocation h t j a
  | .reserveError j f attempt =>
    readyToChoose h t j ∧ j.call.request.kind = .write ∧
      mode h j.call.owner t = .ready ∧ f ≠ .confirmed ∧
      let w := window h j.call.owner j.call.key t
      w.ceiling < attempt.lastIssued ∧
        V0.claimWindow j.call.owner (j.choice 0).best.tag w true = some attempt
  | .dispatch j a pick =>
    earlier h t pick (.choose j a) ∧ liveCall h t j.call j.start ∧
      noEarlier h t (fun x => dispatchedFor x j.start) ∧
      noEarlier h t (fun x => certifiedFor x j.start) ∧
      0 < (j.choice a.round).entry.tag
  | .apply j a pick stream i auth f =>
    auth = j.call.owner ∧ earlier h t stream (.dispatch j a pick) ∧ mode h i t = .ready ∧
      compatible (record h i j.call.key t) (j.choice a.round).entry ∧
      (!f.confirmedAck = true → (record h i j.call.key t).tag < (j.choice a.round).entry.tag)
  | .capture k i e => mode h i t = .ready ∧ record h i k t = e ∧ 0 < e.tag
  | .offer k captured source target e =>
    earlier h t captured (.capture k source e) ∧ source ≠ target ∧ mode h source t ≠ .stopped ∧
      sameIncarnation h captured t source
  | .repair k captured stream source i auth e f =>
    auth = source ∧ earlier h t stream (.offer k captured source i e) ∧ mode h i t = .ready ∧
      compatible (record h i k t) e ∧ (!f.confirmedAck = true → (record h i k t).tag < e.tag)
  | .certify j a pick done =>
    earlier h t pick (.choose j a) ∧ liveCall h t j.call j.start ∧
      noEarlier h t (fun x => certifiedFor x j.start) ∧ certification h j a pick t done
  | .observe j a pick done issued =>
    earlier h t issued (.certify j a pick done) ∧ noEarlier h t (fun x => endedFor x j.start)
  | .reject c b =>
    c.request.kind = .write ∧ liveCall h t c b ∧
      noEarlier h t (fun x => dispatchedFor x b) ∧ noEarlier h t (fun x => certifiedFor x b)
  | .seeRejection c b issued =>
    earlier h t issued (.reject c b) ∧ noEarlier h t (fun x => endedFor x b)
  | .abandon c b => earlier h t b (.invoke c) ∧ noEarlier h t (fun x => endedFor x b)

instance (cfg : Config) (h : History n) (t : Nat) : Decidable (Step cfg h t) := by
  unfold Step
  split <;> infer_instance

def Reachable (cfg : Config) (h : History n) : Prop := ∀ t, Step cfg h t

def events (xs : List (Action n)) : History n := fun i => xs[i]?.getD .idle

theorem finite_reachable (cfg : Config) (xs : List (Action n))
    (steps : ∀ i : Fin xs.length, Step cfg (events xs) i.val) : Reachable cfg (events xs) := by
  intro t
  by_cases inside : t < xs.length
  · exact steps ⟨t, inside⟩
  · have out : xs[t]? = none := List.getElem?_eq_none (by omega)
    simp [Step, events, out]

end Knot.Store
