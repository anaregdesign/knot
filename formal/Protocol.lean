import QuorumRegister

/-!
# A durable event machine for the quorum register

The scheduler proposes events, not successful operations. The guards check
earlier packets and samples against a replayable local transition. Time is
the position of an event; state at position `t` is before event `t`.
-/

namespace Knot.Protocol

abbrev Votes (n : Nat) (α : Type) := Fin n → Option α

def hasMajority (votes : Votes n α) : Prop :=
  n < 2 * ((List.finRange n).filter (fun i => (votes i).isSome)).length

instance (votes : Votes n α) : Decidable (hasMajority votes) :=
  inferInstanceAs (Decidable (_ < _))

def quorum (votes : Votes n α) (majority : hasMajority votes) : Quorum n :=
  ⟨fun i => (votes i).isSome, majority⟩

private theorem mem_members (i : Fin n) : i ∈ List.finRange n :=
  List.mem_ofFn.mpr ⟨i, rfl⟩

inductive Request where
  | get
  | mutate (payload : Option (List UInt8))
  deriving DecidableEq

def Request.kind : Request → Kind
  | .get => .read
  | .mutate _ => .write

inductive RecordClass where
  | entry
  | writerReservation
  deriving DecidableEq

/-- The length field is canonical in the byte encoding; the model treats its
    decoded value as a natural number and does not choose a wire width. -/
def keyFrame (cls : RecordClass) (space key : List UInt8) :
    RecordClass × Nat × List UInt8 :=
  (cls, space.length, space ++ key)

theorem key_frame_injective {a b : RecordClass} {s t x y : List UInt8}
    (same : keyFrame a s x = keyFrame b t y) : a = b ∧ s = t ∧ x = y := by
  refine ⟨congrArg Prod.fst same, ?_, ?_⟩
  · have space := congrArg (fun frame => frame.2.2.take frame.2.1) same
    simpa [keyFrame] using space
  · have key := congrArg (fun frame => frame.2.2.drop frame.2.1) same
    simpa [keyFrame] using key

/-- Take a maximum of actual receipts, with absence only for an empty ballot. -/
def maximum : List (Option Entry) → Option Entry
  | [] => none
  | none :: xs => maximum xs
  | some e :: xs =>
    match maximum xs with
    | none => some e
    | some f => some (install e f)

theorem maximum_spec (xs : List (Option Entry)) :
    match maximum xs with
    | none => ∀ e, some e ∉ xs
    | some best => some best ∈ xs ∧ ∀ e, some e ∈ xs → e.tag ≤ best.tag := by
  induction xs with
  | nil => simp [maximum]
  | cons x xs ih =>
    cases x with
    | none => simpa [maximum] using ih
    | some entry =>
      simp only [maximum]
      cases h : maximum xs with
      | none =>
        rw [h] at ih
        refine ⟨by simp, ?_⟩
        intro e mem
        simp only [List.mem_cons, Option.some.injEq] at mem
        rcases mem with rfl | mem
        · exact Nat.le_refl _
        · exact False.elim (ih e mem)
      | some best =>
        rw [h] at ih
        refine ⟨?_, ?_⟩
        · unfold install
          split <;> simp [ih.1]
        · intro e mem
          simp only [List.mem_cons, Option.some.injEq] at mem
          rcases mem with rfl | mem
          · exact (install_at_least _ best).1
          · exact Nat.le_trans (ih.2 e mem) (install_at_least entry best).2

structure Choice (n : Nat) where
  start : Nat
  owner : Fin n
  request : Request
  votes : Votes n (Nat × Entry)
  round : Nat

def Choice.entries (c : Choice n) : List (Option Entry) :=
  (List.finRange n).map (fun i => (c.votes i).map Prod.snd)

def Choice.best (c : Choice n) : Entry := (maximum c.entries).getD initial

theorem Choice.best_spec (c : Choice n) (majority : hasMajority c.votes) :
    (∃ i t, c.votes i = some (t, c.best)) ∧
    ∀ i t e, c.votes i = some (t, e) → e.tag ≤ c.best.tag := by
  obtain ⟨member, inQ, _⟩ := (quorum c.votes majority).intersects (quorum c.votes majority)
  have present : (c.votes member).isSome = true := inQ
  obtain ⟨⟨time, entry⟩, vote⟩ := Option.isSome_iff_exists.mp present
  have mem : some entry ∈ c.entries :=
    List.mem_map.mpr ⟨member, mem_members member, by simp [vote]⟩
  have spec := maximum_spec c.entries
  cases eq : maximum c.entries with
  | none =>
    rw [eq] at spec
    exact False.elim (spec entry mem)
  | some best =>
    rw [eq] at spec
    simp only [Choice.best, eq, Option.getD_some]
    obtain ⟨i, _, selected⟩ := List.mem_map.mp spec.1
    cases hi : c.votes i with
    | none => simp [hi] at selected
    | some receipt =>
      simp only [hi, Option.map_some, Option.some.injEq] at selected
      refine ⟨⟨i, receipt.1, ?_⟩, fun j t e vote => ?_⟩
      · rw [← selected]
        exact hi
      · exact spec.2 e (List.mem_map.mpr ⟨j, mem_members j, by simp [vote]⟩)

def Choice.entry (c : Choice n) : Entry :=
  match c.request with
  | .get => c.best
  | .mutate value => ⟨orderTag c.owner c.round, value⟩

inductive Certificate (n : Nat) where
  | fast
  | applied (votes : Votes n Nat)

inductive Event (n : Nat) where
  | idle
  | invoke (owner : Fin n) (request : Request)
  | sample (start : Nat) (peer : Fin n) (entry : Entry)
  | select (choice : Choice n)
  | apply (selected : Nat) (peer : Fin n) (entry : Entry)
  | repairSend (source target : Fin n) (entry : Entry)
  | repairCapture (source : Fin n) (entry : Entry)
  | repairApply (sent : Nat) (peer : Fin n) (entry : Entry)
  | succeed (selected : Nat) (certificate : Certificate n)
  | timeout (start : Nat)
  | crash (peer : Fin n)
  | reopen (peer : Fin n)

abbrev Schedule (n : Nat) := Nat → Event n

def delivery (ev : Schedule n) (t : Nat) (i : Fin n) : Option Entry :=
  match ev t with
  | .apply _ peer e | .repairApply _ peer e => if i = peer then some e else none
  | _ => none

def durable (ev : Schedule n) (i : Fin n) (t : Nat) : Entry :=
  replicaState (delivery ev) i t

def online (ev : Schedule n) (i : Fin n) : Nat → Bool
  | 0 => true
  | t + 1 =>
    match ev t with
    | .crash peer => if i = peer then false else online ev i t
    | .reopen peer => if i = peer then true else online ev i t
    | _ => online ev i t

/-- The greatest selected round. A physical reservation may cover higher unused rounds. -/
def reservation (ev : Schedule n) (i : Fin n) : Nat → Nat
  | 0 => 0
  | t + 1 =>
    match ev t with
    | .select c =>
      if c.owner = i ∧ c.request.kind = .write then max c.round (reservation ev i t)
      else reservation ev i t
    | _ => reservation ev i t

/-- These checks compare packet fields, not just identifiers or vote counts. -/
def isInvoke (event : Event n) (startOwner : Fin n) (req : Request) : Bool :=
  match event with
  | .invoke owner request => decide (owner = startOwner ∧ request = req)
  | _ => false

def isSample (event : Event n) (start : Nat) (member : Fin n) (entry : Entry) : Bool :=
  match event with
  | .sample b i e => decide (b = start ∧ i = member ∧ e = entry)
  | _ => false

def isApply (event : Event n) (selected : Nat) (member : Fin n) (entry : Entry) : Bool :=
  match event with
  | .apply c i e => decide (c = selected ∧ i = member ∧ e = entry)
  | _ => false

def selectedFor (event : Event n) (start : Nat) : Bool :=
  match event with
  | .select c => c.start == start
  | _ => false

def timedOut (event : Event n) (start : Nat) : Bool :=
  match event with
  | .timeout b => b == start
  | _ => false

def replied (event : Event n) (selected : Nat) : Bool :=
  match event with
  | .succeed c _ => c == selected
  | _ => false

def isRequest (event : Event n) : Bool :=
  match event with
  | .invoke .. => true
  | _ => false

def selected (event : Event n) : Option (Choice n) :=
  match event with
  | .select c => some c
  | _ => none

def succeededFor (ev : Schedule n) (event : Event n) (start : Nat) : Bool :=
  match event with
  | .succeed atSelection _ => selectedFor (ev atSelection) start
  | _ => false

def carries (event : Event n) (entry : Entry) : Bool :=
  match selected event with
  | none => false
  | some c => decide (c.entry = entry)

def isSent (event : Event n) (target : Fin n) (entry : Entry) : Bool :=
  match event with
  | .repairSend _ i e => decide (i = target ∧ e = entry)
  | .repairCapture source e => decide (source ≠ target ∧ e = entry)
  | _ => false

def validVote (ev : Schedule n) (c : Choice n) (t : Nat) (i : Fin n) : Prop :=
  match c.votes i with
  | none => True
  | some (s, e) => c.start < s ∧ s < t ∧ isSample (ev s) c.start i e = true

def validReceipt (ev : Schedule n) (atSelection : Nat) (entry : Entry)
    (votes : Votes n Nat) (t : Nat) (i : Fin n) : Prop :=
  match votes i with
  | none => True
  | some s => atSelection < s ∧ s < t ∧ isApply (ev s) atSelection i entry = true

def validCertificate (ev : Schedule n) (c : Choice n) (atSelection t : Nat) : Certificate n → Prop
  | .fast => c.request.kind = .read ∧
      ∀ i, ((c.votes i).map (fun vote => vote.2.tag)).all (· == c.best.tag) = true
  | .applied votes => hasMajority votes ∧ ∀ i, validReceipt ev atSelection c.entry votes t i

def validReservation (ev : Schedule n) (limit t : Nat) (c : Choice n) : Prop :=
  c.request.kind = .write →
    nextRound n c.best.tag (reservation ev c.owner t) ≤ c.round ∧ c.entry.tag ≤ limit

def ValidAt (ev : Schedule n) (limit t : Nat) : Prop :=
  match ev t with
  | .idle | .crash _ | .reopen _ => True
  | .invoke owner _ => online ev owner t = true
  | .sample start peer e =>
      start < t ∧ isRequest (ev start) = true ∧ online ev peer t = true ∧ durable ev peer t = e
  | .select c =>
      c.start < t ∧ isInvoke (ev c.start) c.owner c.request = true ∧
        online ev c.owner t = true ∧ (∀ s : Fin t, selectedFor (ev s) c.start = false) ∧
        hasMajority c.votes ∧ (∀ i, validVote ev c t i) ∧ validReservation ev limit t c
  | .apply atSelection peer e =>
      atSelection < t ∧ carries (ev atSelection) e = true ∧ online ev peer t = true
  | .repairSend source _ e | .repairCapture source e =>
      online ev source t = true ∧ durable ev source t = e
  | .repairApply sent peer e => sent < t ∧ isSent (ev sent) peer e = true ∧ online ev peer t = true
  | .succeed atSelection cert =>
      atSelection < t ∧ (∀ s : Fin t, replied (ev s) atSelection = false) ∧
        match selected (ev atSelection) with
        | none => False
        | some c => online ev c.owner t = true ∧
            (∀ s : Fin t, timedOut (ev s) c.start = false) ∧ validCertificate ev c atSelection t cert
  | .timeout start => start < t ∧ isRequest (ev start) = true ∧
      ∀ s : Fin t, timedOut (ev s) start = false ∧ succeededFor ev (ev s) start = false

def events (log : List (Event n)) : Schedule n := fun t => log[t]?.getD .idle

def Accepted (ev : Schedule n) (limit : Nat) : Prop := ∀ t, ValidAt ev limit t

theorem reservation_monotone (ev : Schedule n) (i : Fin n) {a b : Nat} (order : a ≤ b) :
    reservation ev i a ≤ reservation ev i b := by
  induction order with
  | refl => exact Nat.le_refl _
  | @step t _ ih =>
    apply Nat.le_trans ih
    cases h : ev t <;> simp [reservation, h]
    split
    · exact Nat.le_max_right ..
    · exact Nat.le_refl _

theorem reserves_new_round {ev : Schedule n} {limit t : Nat} {c : Choice n}
    (chosen : ev t = .select c) (accepted : ValidAt ev limit t) (write : c.request.kind = .write) :
    reservation ev c.owner t < c.round ∧ c.round ≤ reservation ev c.owner (t + 1) ∧ c.entry.tag ≤ limit := by
  simp only [ValidAt, chosen] at accepted
  obtain ⟨round, cap⟩ := accepted.2.2.2.2.2.2 write
  refine ⟨?_, ?_, cap⟩
  · exact Nat.lt_of_lt_of_le (nextRound_larger c.owner c.best.tag (reservation ev c.owner t)).1 round
  · simp [reservation, chosen, write, Nat.le_max_left]

theorem round_never_reused {ev : Schedule n} {limit : Nat} (valid : Accepted ev limit)
    {a b : Nat} {x y : Choice n} (xa : ev a = .select x) (yb : ev b = .select y)
    (wx : x.request.kind = .write) (wy : y.request.kind = .write)
    (owner : x.owner = y.owner) (round : x.round = y.round) : a = b := by
  have increasing {a b : Nat} {x y : Choice n}
      (xa : ev a = .select x) (yb : ev b = .select y)
      (wx : x.request.kind = .write) (wy : y.request.kind = .write)
      (owner : x.owner = y.owner) (order : a < b) : x.round < y.round := by
    have xstored := (reserves_new_round xa (valid a) wx).2.1
    rw [owner] at xstored
    have stored := reservation_monotone ev y.owner (Nat.succ_le_of_lt order)
    exact Nat.lt_of_le_of_lt (Nat.le_trans xstored stored) (reserves_new_round yb (valid b) wy).1
  rcases Nat.lt_trichotomy a b with lt | eq | gt
  · exact False.elim (Nat.ne_of_lt (increasing xa yb wx wy owner lt) round)
  · exact eq
  · exact False.elim (Nat.ne_of_lt (increasing yb xa wy wx owner.symm gt) round.symm)

theorem durable_apply {ev : Schedule n} {t : Nat} {i : Fin n} {e : Entry}
    (applied : delivery ev t i = some e) :
    durable ev i (t + 1) = install (durable ev i t) e := by
  simp [durable, replicaState, applied]

theorem crash_preserves_durable {ev : Schedule n} {t : Nat} {i : Fin n} (crash : ev t = .crash i) :
    durable ev i (t + 1) = durable ev i t ∧ reservation ev i (t + 1) = reservation ev i t := by
  simp [durable, replicaState, delivery, reservation, crash]

theorem reopen_preserves_durable {ev : Schedule n} {t : Nat} {i : Fin n} (reopen : ev t = .reopen i) :
    durable ev i (t + 1) = durable ev i t ∧ reservation ev i (t + 1) = reservation ev i t := by
  simp [durable, replicaState, delivery, reservation, reopen]

private theorem sample_event {event : Event n} {start : Nat} {i : Fin n} {e : Entry}
    (sample : isSample event start i e = true) : event = .sample start i e := by
  cases event <;> simp [isSample] at sample ⊢
  exact sample

private theorem apply_event {event : Event n} {selection : Nat} {i : Fin n} {e : Entry}
    (receipt : isApply event selection i e = true) : event = .apply selection i e := by
  cases event <;> simp [isApply] at receipt ⊢
  exact receipt

private theorem selected_entry {event : Event n} {e : Entry} (packet : carries event e = true) :
    ∃ c, event = .select c ∧ c.entry = e := by
  cases event <;> simp [carries, selected] at packet ⊢
  assumption

theorem repair_source {ev : Schedule n} {limit s : Nat} {i : Fin n} {e : Entry}
    (valid : ValidAt ev limit s) (packet : isSent (ev s) i e = true) :
    ∃ source, durable ev source s = e := by
  cases h : ev s <;> simp [isSent, h] at packet
  all_goals
    rw [ValidAt, h] at valid
    exact ⟨_, valid.2.trans packet.2⟩

private theorem vote_facts {ev : Schedule n} {limit t s : Nat} {c : Choice n} {i : Fin n} {e : Entry}
    (valid : Accepted ev limit) (chosen : ev t = .select c) (vote : c.votes i = some (s, e)) :
    c.start < s ∧ s < t ∧ durable ev i s = e := by
  have picked := valid t
  simp only [ValidAt, chosen] at picked
  have voted := picked.2.2.2.2.2.1 i
  simp only [validVote, vote] at voted
  have sampled := valid s
  simp only [ValidAt, sample_event voted.2.2] at sampled
  exact ⟨voted.1, voted.2.1, sampled.2.2.2⟩

private theorem choice_majority {ev : Schedule n} {limit t : Nat} {c : Choice n}
    (valid : Accepted ev limit) (chosen : ev t = .select c) : hasMajority c.votes := by
  have picked := valid t
  simp only [ValidAt, chosen] at picked
  exact picked.2.2.2.2.1

theorem tag_allocated (c : Choice n) (write : c.request.kind = .write) :
    c.entry.tag = orderTag c.owner c.round := by
  cases req : c.request <;> simp_all [Request.kind, Choice.entry]

private theorem read_selected_entry (c : Choice n) (read : c.request.kind = .read) :
    c.entry = c.best := by
  cases req : c.request <;> simp_all [Request.kind, Choice.entry]

theorem mutations_exceed_query {ev : Schedule n} {limit t : Nat} {c : Choice n}
    (valid : Accepted ev limit) (chosen : ev t = .select c) (write : c.request.kind = .write) :
    c.best.tag < c.entry.tag := by
  have picked := valid t
  simp only [ValidAt, chosen] at picked
  rw [tag_allocated c write]
  have product := Nat.mul_le_mul_right n (picked.2.2.2.2.2.2 write).1
  refine Nat.lt_of_lt_of_le (nextRound_larger c.owner c.best.tag (reservation ev c.owner t)).2 ?_
  unfold orderTag
  omega

def Origin (ev : Schedule n) (t : Nat) (e : Entry) : Prop :=
  e = initial ∨ ∃ atSelection c, atSelection ≤ t ∧ ev atSelection = .select c ∧
    c.request.kind = .write ∧ c.entry = e

private theorem Origin.later {ev : Schedule n} {a b : Nat} {e : Entry}
    (origin : Origin ev a e) (order : a ≤ b) : Origin ev b e := by
  rcases origin with eq | ⟨s, c, before, chosen, write, eq⟩
  · exact Or.inl eq
  · exact Or.inr ⟨s, c, Nat.le_trans before order, chosen, write, eq⟩

theorem provenance {ev : Schedule n} {limit : Nat} (valid : Accepted ev limit) (t : Nat) :
    (∀ i, Origin ev t (durable ev i t)) ∧ (∀ i e, delivery ev t i = some e → Origin ev t e) := by
  induction t using Nat.strongRecOn with
  | ind t ih =>
    refine ⟨?_, ?_⟩
    · intro i
      cases t with
      | zero => exact Or.inl rfl
      | succ s =>
        have prev := ih s (Nat.lt_succ_self _)
        cases msg : delivery ev s i with
        | none => simpa [durable, replicaState, msg] using (prev.1 i).later (Nat.le_succ s)
        | some e =>
          rw [durable_apply msg]
          simp only [install]
          split
          · exact (prev.2 i e msg).later (Nat.le_succ _)
          · exact (prev.1 i).later (Nat.le_succ _)
    · intro i e msg
      have step := valid t
      cases h : ev t <;> simp [delivery, h] at msg
      case apply s peer sent =>
        simp only [ValidAt, h] at step
        by_cases dest : i = peer
        · simp [dest] at msg
          subst e
          obtain ⟨c, chosen, entry⟩ := selected_entry step.2.1
          cases req : c.request with
          | mutate value =>
            exact Or.inr ⟨s, c, Nat.le_of_lt step.1, chosen, by simp [req, Request.kind], entry⟩
          | get =>
            obtain ⟨source, seenAt, vote⟩ := (c.best_spec (choice_majority valid chosen)).1
            obtain ⟨_, earlier, value⟩ := vote_facts valid chosen vote
            rw [← entry, read_selected_entry c (by simp [req, Request.kind]), ← value]
            exact ((ih seenAt (Nat.lt_trans earlier step.1)).1 source).later (by omega)
        · simp [dest] at msg
      case repairApply s peer sent =>
        simp only [ValidAt, h] at step
        by_cases dest : i = peer
        · simp [dest] at msg
          subst e
          obtain ⟨source, snapshot⟩ := repair_source (valid s) step.2.1
          rw [← snapshot]
          exact ((ih s step.1).1 source).later (Nat.le_of_lt step.1)
        · simp [dest] at msg

theorem same_origin_tag {ev : Schedule n} {limit u v : Nat} {a b : Entry}
    (valid : Accepted ev limit) (ha : Origin ev u a) (hb : Origin ev v b)
    (tag : a.tag = b.tag) : a = b := by
  rcases ha with rfl | ⟨x, cx, _, hx, wx, ex⟩ <;> rcases hb with rfl | ⟨y, cy, _, hy, wy, ey⟩
  · rfl
  · rw [← ey, tag_allocated cy wy] at tag
    exact (Nat.succ_ne_zero _ tag.symm).elim
  · rw [← ex, tag_allocated cx wx] at tag
    exact (Nat.succ_ne_zero _ tag).elim
  · rw [← ex, ← ey, tag_allocated cx wx, tag_allocated cy wy] at tag
    obtain ⟨owner, round⟩ := orderTag_injective tag
    have same := round_never_reused valid hx hy wx wy owner round
    rw [same, hy] at hx
    cases hx
    exact ex.symm.trans ey

theorem fresh_fast_certificate {ev : Schedule n} {limit atSelection t : Nat} {c : Choice n}
    (valid : Accepted ev limit) (pick : ev atSelection = .select c)
    (cert : validCertificate ev c atSelection t .fast) :
    c.request.kind = .read ∧ ∀ i s e, c.votes i = some (s, e) → (durable ev i s).tag = c.entry.tag := by
  refine ⟨cert.1, fun i s e vote => ?_⟩
  have same := cert.2 i
  simp only [vote, Option.map_some, Option.all_some, beq_iff_eq] at same
  rw [(vote_facts valid pick vote).2.2, read_selected_entry c cert.1, same]

theorem receipt_durable {ev : Schedule n} {selectAt t : Nat} {e : Entry}
    {votes : Votes n Nat} {i : Fin n} {s : Nat}
    (valid : validReceipt ev selectAt e votes t i) (vote : votes i = some s) :
    selectAt ≤ s + 1 ∧ s + 1 ≤ t ∧ e.tag ≤ (durable ev i (s + 1)).tag := by
  simp only [validReceipt, vote] at valid
  have msg : delivery ev s i = some e := by
    simp [delivery, apply_event valid.2.2]
  rw [durable_apply msg]
  exact ⟨by omega, by omega, (install_at_least (durable ev i s) e).2⟩

theorem receipt_cannot_count_as_two_members {ev : Schedule n} {atSelection t s : Nat} {e : Entry}
    {votes : Votes n Nat} {i j : Fin n} (receipts : ∀ peer, validReceipt ev atSelection e votes t peer)
    (vi : votes i = some s) (vj : votes j = some s) : i = j := by
  have hi := receipts i
  have hj := receipts j
  simp only [validReceipt, vi] at hi
  simp only [validReceipt, vj] at hj
  have same := (apply_event hi.2.2).symm.trans (apply_event hj.2.2)
  cases same
  rfl

theorem votes_enable_choice (ev : Schedule n) (limit t : Nat) (c : Choice n)
    (invocation : isInvoke (ev c.start) c.owner c.request = true) (opened : c.start < t)
    (ownerOnline : online ev c.owner t = true)
    (firstChoice : ∀ s : Fin t, selectedFor (ev s) c.start = false)
    (majority : hasMajority c.votes) (votes : ∀ i, validVote ev c t i)
    (fits : c.request.kind = .write →
      orderTag c.owner (nextRound n c.best.tag (reservation ev c.owner t)) ≤ limit) :
    ∃ choice : Choice n, choice.request = c.request ∧ choice.votes = c.votes ∧
      (ev t = .select choice → ValidAt ev limit t) := by
  let choice := { c with round := nextRound n c.best.tag (reservation ev c.owner t) }
  refine ⟨choice, rfl, rfl, fun step => ?_⟩
  simp only [ValidAt, step]
  refine ⟨opened, invocation, ownerOnline, firstChoice, majority, votes, fun write => ⟨Nat.le_refl _, ?_⟩⟩
  rw [tag_allocated choice write]
  exact fits write

theorem receipts_enable_reply {ev : Schedule n} {limit atSelection t : Nat} {c : Choice n}
    {votes : Votes n Nat} (pick : ev atSelection = .select c) (earlier : atSelection < t)
    (ownerOnline : online ev c.owner t = true) (noReply : ∀ s : Fin t, replied (ev s) atSelection = false)
    (noTimeout : ∀ s : Fin t, timedOut (ev s) c.start = false)
    (majority : hasMajority votes) (receipts : ∀ i, validReceipt ev atSelection c.entry votes t i)
    (step : ev t = .succeed atSelection (.applied votes)) : ValidAt ev limit t := by
  simp only [ValidAt, step, pick, selected, validCertificate]
  exact ⟨earlier, noReply, ownerOnline, noTimeout, majority, receipts⟩

def response (ev : Schedule n) (h atSelection : Nat) : Option Nat :=
  (List.range h).find? fun t => replied (ev t) atSelection

private theorem response_event {ev : Schedule n} {h atSelection t : Nat}
    (resp : response ev h atSelection = some t) : ∃ cert, ev t = .succeed atSelection cert := by
  have hit := List.find?_some resp
  cases ht : ev t <;> simp [replied, ht] at hit ⊢
  assumption

theorem timeout_disallows_success {ev : Schedule n} {limit b atSelection t : Nat} {c : Choice n}
    {cert : Certificate n} (valid : Accepted ev limit) (pick : ev atSelection = .select c)
    (timeout : ev b = .timeout c.start) (earlier : b < t) (success : ev t = .succeed atSelection cert) :
    False := by
  have step := valid t
  simp only [ValidAt, success, pick, selected] at step
  simpa [timeout, timedOut] using step.2.2.2.1 ⟨b, earlier⟩

private def operation (ev : Schedule n) (first : Fin n) (h atSelection : Nat) : Operation n :=
  match selected (ev atSelection) with
  | none => ⟨.read, 0, 0, none, initial, first, 0⟩
  | some c => ⟨c.request.kind, c.start, atSelection, response ev h atSelection, c.entry, c.owner, c.round⟩

private def atTime (fallback : Nat) (receipt : Option (Nat × Entry)) : Nat :=
  (receipt.map Prod.fst).getD fallback

private theorem member_vote {votes : Votes n α} {majority : hasMajority votes}
    {i : Fin n} (mem : (quorum votes majority).member i = true) :
    ∃ vote, votes i = some vote :=
  Option.isSome_iff_exists.mp mem

private def ballot (event : Event n) : Votes n (Nat × Entry) :=
  match event with
  | .select c => c.votes
  | _ => fun _ => some (0, initial)

private theorem ballot_majority (ev : Schedule n) (limit : Nat) (first : Fin n)
    (valid : Accepted ev limit) (t : Nat) : hasMajority (ballot (ev t)) := by
  have positive := first.isLt
  have allVotes : hasMajority (fun _ : Fin n => some (0, initial)) := by
    have allMembers : ((List.finRange n).filter (fun _ => true)) = List.finRange n :=
      List.filter_eq_self.mpr fun _ _ => rfl
    unfold hasMajority
    change n < 2 * ((List.finRange n).filter (fun _ => true)).length
    rw [allMembers, List.length_finRange]
    omega
  cases h : ev t <;> (first | exact allVotes | exact choice_majority valid h)

private def query (ev : Schedule n) (limit : Nat) (first : Fin n)
    (valid : Accepted ev limit) (t : Nat) : Samples n :=
  ⟨quorum (ballot (ev t)) (ballot_majority ev limit first valid t), fun i => atTime t (ballot (ev t) i)⟩

private theorem no_packet_after_end (log : List (Event n)) {t : Nat} {i : Fin n} {e : Entry}
    (packet : delivery (events log) t i = some e) : t < log.length := by
  by_cases ht : t < log.length
  · exact ht
  · have none : log[t]? = none := List.getElem?_eq_none (by omega)
    simp [delivery, events, none] at packet

/-- Non-selection positions are silent initial reads in `Run`, and never enter its completed history. -/
def toRun (log : List (Event n)) (limit : Nat) (first : Fin n)
    (valid : Accepted (events log) limit) : Run n log.length where
  op o := operation (events log) first log.length o.val
  deliver := delivery (events log)
  provenance t i e packet := by
    rcases (provenance valid t).2 i e packet with initial | ⟨atSelection, c, before, pick, write, entry⟩
    · exact Or.inl initial
    · have bounded := no_packet_after_end log packet
      refine Or.inr ⟨⟨atSelection, by omega⟩, ?_⟩
      simpa [operation, pick, selected] using And.intro write (And.intro before entry)
  tagAllocated o write := by
    cases h : events log o.val <;> simp only [operation, h, selected] at write ⊢
    all_goals first | contradiction | exact tag_allocated _ write
  reservationUnique a b wa wb owner round := by
    cases ha : events log a.val <;> simp only [operation, ha, selected] at wa owner round
    all_goals try contradiction
    cases hb : events log b.val <;> simp only [operation, hb, selected] at wb owner round
    all_goals first | contradiction | exact Fin.ext (round_never_reused valid ha hb wa wb owner round)
  query o := query (events log) limit first valid o.val
  queryTime o i mem := by
    cases h : events log o.val
    all_goals simp only [operation, query, h, selected, ballot] at mem ⊢
    all_goals try exact ⟨Nat.le_refl _, Nat.le_refl _⟩
    obtain ⟨⟨s, e⟩, vote⟩ := member_vote mem
    obtain ⟨start, before, _⟩ := vote_facts valid h vote
    simp [atTime, vote, Nat.le_of_lt start, Nat.le_of_lt before]
  queryBound o i mem := by
    cases h : events log o.val
    all_goals simp only [operation, query, h, selected, ballot] at mem ⊢
    all_goals try exact Nat.le_refl 0
    case select c =>
      obtain ⟨⟨s, e⟩, vote⟩ := member_vote mem
      obtain ⟨_, _, snapshot⟩ := vote_facts valid h vote
      have bound := (c.best_spec (choice_majority valid h)).2 i s e vote
      simp only [atTime, vote, Option.map_some, Option.getD_some]
      change if c.request.kind = .write then (durable _ i s).tag < c.entry.tag
        else (durable _ i s).tag ≤ c.entry.tag
      rw [snapshot]
      cases kind : c.request.kind with
      | write =>
        rw [if_pos rfl]
        exact Nat.lt_of_le_of_lt bound (mutations_exceed_query valid h kind)
      | read =>
        rw [if_neg (by decide), read_selected_entry _ kind]
        exact bound
  readWitness o read := by
    cases h : events log o.val
    all_goals simp only [operation, query, h, selected, ballot] at read ⊢
    all_goals try exact ⟨first, rfl, rfl⟩
    obtain ⟨i, s, vote⟩ := (Choice.best_spec _ (choice_majority valid h)).1
    obtain ⟨_, _, entry⟩ := vote_facts valid h vote
    refine ⟨i, by simp [quorum, vote], ?_⟩
    simpa [atTime, vote, read_selected_entry _ read] using entry
  responseRule o t resp := by
    cases h : events log o.val
    all_goals simp only [operation, h, selected] at resp ⊢
    all_goals try contradiction
    obtain ⟨cert, replied⟩ := response_event resp
    have success := valid t
    simp only [ValidAt, replied, h, selected] at success
    refine ⟨Nat.le_of_lt success.1, ?_⟩
    cases cert with
    | fast =>
      have ⟨read, exactTag⟩ := fresh_fast_certificate valid h success.2.2.2.2
      refine Or.inr ⟨read, fun i mem => ?_⟩
      simp only [query, h, ballot] at mem ⊢
      obtain ⟨⟨s, e⟩, vote⟩ := member_vote mem
      simpa [atTime, vote] using exactTag i s e vote
    | applied votes =>
      have ack := success.2.2.2.2
      simp only [validCertificate] at ack
      refine Or.inl ⟨⟨quorum votes ack.1, fun i => ((votes i).getD t) + 1⟩, fun i mem => ?_⟩
      obtain ⟨s, vote⟩ := member_vote mem
      simpa [vote] using receipt_durable (ack.2 i) vote

theorem accepted_log_linearizes (log : List (Event n)) (limit : Nat) (first : Fin n)
    (valid : Accepted (events log) limit) :
    let run := toRun log limit first valid
    ∃ seq : List (Fin log.length), (∀ o, o ∈ seq ↔ run.Kept o) ∧ seq.Pairwise run.Before ∧
      (∀ a b t, (run.op a).response = some t → t < (run.op b).start → run.Before a b) ∧
      (∀ r, r ∈ seq → (run.op r).kind = .read → run.LegalRead r) :=
  (toRun log limit first valid).linearizable

private instance (ev : Schedule n) (c : Choice n) (t : Nat) (i : Fin n) :
    Decidable (validVote ev c t i) := by
  unfold validVote
  split <;> infer_instance

private instance (ev : Schedule n) (atSelection : Nat) (e : Entry) (votes : Votes n Nat)
    (t : Nat) (i : Fin n) : Decidable (validReceipt ev atSelection e votes t i) := by
  unfold validReceipt
  split <;> infer_instance

private instance (ev : Schedule n) (c : Choice n) (atSelection t : Nat) (cert : Certificate n) :
    Decidable (validCertificate ev c atSelection t cert) := by
  cases cert <;> unfold validCertificate <;> infer_instance

private instance (ev : Schedule n) (limit t : Nat) (c : Choice n) :
    Decidable (validReservation ev limit t c) := by
  unfold validReservation
  infer_instance

instance (ev : Schedule n) (limit t : Nat) : Decidable (ValidAt ev limit t) := by
  unfold ValidAt
  split
  all_goals first | infer_instance | (split <;> infer_instance)

theorem finite_checker_sound (log : List (Event n)) (limit : Nat)
    (checked : ∀ t : Fin log.length, ValidAt (events log) limit t.val) :
    Accepted (events log) limit := by
  intro t
  by_cases inLog : t < log.length
  · exact checked ⟨t, inLog⟩
  · have beyond : log[t]? = none := List.getElem?_eq_none (by omega)
    simp [ValidAt, events, beyond]

section Repair

def sweepTarget (positive : 0 < n) (turn : Nat) : Fin n :=
  ⟨turn % n, Nat.mod_lt _ positive⟩

theorem sweep_revisits (i : Fin n) (after : Nat) :
    ∃ turn ≥ after, sweepTarget (Nat.zero_lt_of_lt i.isLt) turn = i := by
  have enough := Nat.le_mul_of_pos_right after (Nat.zero_lt_of_lt i.isLt)
  refine ⟨after * n + i.val, by omega, Fin.ext ?_⟩
  change (after * n + i.val) % n = i.val
  rw [Nat.mul_add_mod_self_right, Nat.mod_eq_of_lt i.isLt]

def repairOffer (ev : Schedule n) (source : Fin n) (turn sentAt : Nat) : Event n :=
  .repairSend source (sweepTarget (Nat.zero_lt_of_lt source.isLt) turn) (durable ev source sentAt)

theorem sweep_offers_repeat (ev : Schedule n) (source target : Fin n) (slots : Nat → Nat)
    (laterSlots : ∀ turn, turn ≤ slots turn)
    (worker : ∀ turn, ev (slots turn) = repairOffer ev source turn (slots turn)) :
    ∀ after, ∃ t ≥ after, ev t = .repairSend source target (durable ev source t) := by
  intro after
  obtain ⟨turn, past, targetTurn⟩ := sweep_revisits target after
  refine ⟨slots turn, Nat.le_trans past (laterSlots turn), ?_⟩
  rw [worker turn, repairOffer, targetTurn]

/-- The scheduler and transport give each target a fresh successful repair from
    the surviving source. This does not assume anything about the packet's value. -/
def FairRepair (ev : Schedule n) (cut : Nat) (source : Fin n) (healthy : Fin n → Bool) : Prop :=
  ∀ target, healthy target = true → ∃ sent arrived e, cut ≤ sent ∧ sent < arrived ∧
    ev sent = .repairSend source target e ∧ ev arrived = .repairApply sent target e

private theorem bounded_after {ev : Schedule n} {cut cap t : Nat}
    (atCut : ∀ i, (durable ev i cut).tag ≤ cap)
    (quiet : ∀ s i e, cut ≤ s → delivery ev s i = some e → e.tag ≤ cap)
    (later : cut ≤ t) (i : Fin n) : (durable ev i t).tag ≤ cap := by
  induction later with
  | refl => exact atCut i
  | @step s order ih =>
    cases msg : delivery ev s i with
    | none => simpa [durable, replicaState, msg] using ih
    | some e =>
      rw [durable_apply msg]
      have inbound := quiet s i e order msg
      unfold install
      split <;> assumption

private theorem finite_deadline {α : Type} (targets : List α) (p : α → Nat → Prop)
    (ready : ∀ i ∈ targets, ∃ t, ∀ later ≥ t, p i later) :
    ∃ t, ∀ i ∈ targets, ∀ later ≥ t, p i later := by
  induction targets with
  | nil => exact ⟨0, by simp⟩
  | cons i targets ih =>
    obtain ⟨head, headReady⟩ := ready i (List.mem_cons_self ..)
    obtain ⟨tail, tailReady⟩ := ih (fun j hj => ready j (List.mem_cons_of_mem _ hj))
    refine ⟨max head tail, fun j mem t after => ?_⟩
    rcases List.mem_cons.mp mem with rfl | inTail
    · exact headReady t (Nat.le_trans (Nat.le_max_left ..) after)
    · exact tailReady j inTail t (Nat.le_trans (Nat.le_max_right ..) after)

/-- After a stable cut, all healthy members eventually hold the surviving
    maximum entry permanently. The result also applies when that entry is a tombstone. -/
theorem repair_converges_from_capture {ev : Schedule n} {limit cut : Nat} {source : Fin n}
    {healthy : Fin n → Bool}
    (valid : Accepted ev limit) (latest : Entry) (survives : durable ev source cut = latest)
    (atCut : ∀ i, (durable ev i cut).tag ≤ latest.tag)
    (quiet : ∀ s i e, cut ≤ s → delivery ev s i = some e → e.tag ≤ latest.tag)
    (fair : ∀ target, healthy target = true → target ≠ source →
      ∃ s a e, cut ≤ s ∧ s < a ∧ durable ev source s = e ∧ ev a = .repairApply s target e) :
    ∃ t, ∀ i, healthy i = true → ∀ later ≥ t, durable ev i later = latest := by
  have origin : Origin ev cut latest := survives ▸ (provenance valid cut).1 source
  have stays {i : Fin n} {t : Nat} (later : cut ≤ t)
      (reached : latest.tag ≤ (durable ev i t).tag) : durable ev i t = latest :=
    same_origin_tag valid ((provenance valid t).1 i) origin
      (Nat.le_antisymm (bounded_after atCut quiet later i) reached)
  let members := (List.finRange n).filter healthy
  obtain ⟨stop, ready⟩ := finite_deadline members (fun i t => durable ev i t = latest) (by
    intro i member
    by_cases same : i = source
    · subst i
      refine ⟨cut, fun t later => stays later ?_⟩
      exact survives ▸ replica_monotone (delivery ev) source later
    obtain ⟨sentAt, arrivesAt, e, pastCut, arrives, captured, delivered⟩ :=
      fair i (List.mem_filter.mp member).2 same
    have fromMax := replica_monotone (delivery ev) source pastCut
    rw [← show durable ev source cut = replicaState (delivery ev) source cut from rfl, survives] at fromMax
    have sentLatest : e = latest := captured.symm.trans (stays pastCut fromMax)
    have msg : delivery ev arrivesAt i = some latest := by simp [delivery, delivered, sentLatest]
    have applied : latest.tag ≤ (durable ev i (arrivesAt + 1)).tag := by
      rw [durable_apply msg]
      exact (install_at_least (durable ev i arrivesAt) latest).2
    refine ⟨arrivesAt + 1, fun t later => stays (by omega) ?_⟩
    exact Nat.le_trans applied (replica_monotone (delivery ev) i later))
  exact ⟨stop, fun i h t later => ready i (List.mem_filter.mpr ⟨mem_members i, h⟩) t later⟩

theorem repair_converges {ev : Schedule n} {limit cut : Nat} {source : Fin n} {healthy : Fin n → Bool}
    (valid : Accepted ev limit) (latest : Entry) (survives : durable ev source cut = latest)
    (atCut : ∀ i, (durable ev i cut).tag ≤ latest.tag)
    (quiet : ∀ s i e, cut ≤ s → delivery ev s i = some e → e.tag ≤ latest.tag)
    (fair : FairRepair ev cut source healthy) :
    ∃ t, ∀ i, healthy i = true → ∀ later ≥ t, durable ev i later = latest := by
  apply repair_converges_from_capture valid latest survives atCut quiet
  intro i up _
  obtain ⟨s, a, e, fresh, later, sent, applied⟩ := fair i up
  have step := valid s
  simp only [ValidAt, sent] at step
  exact ⟨s, a, e, fresh, later, step.2, applied⟩

theorem periodic_repair_converges {ev : Schedule n} {limit cut : Nat} {source : Fin n}
    {healthy : Fin n → Bool} (valid : Accepted ev limit) (latest : Entry)
    (survives : durable ev source cut = latest)
    (atCut : ∀ i, (durable ev i cut).tag ≤ latest.tag)
    (quiet : ∀ s i e, cut ≤ s → delivery ev s i = some e → e.tag ≤ latest.tag)
    (slots : Nat → Nat) (laterSlots : ∀ turn, turn ≤ slots turn)
    (worker : ∀ turn, ev (slots turn) = repairOffer ev source turn (slots turn))
    (deliveryFair : ∀ target, healthy target = true →
      (∀ after, ∃ t ≥ after, ev t = .repairSend source target (durable ev source t)) →
      ∃ sent arrived, cut ≤ sent ∧ sent < arrived ∧
        ev sent = .repairSend source target (durable ev source sent) ∧
        ev arrived = .repairApply sent target (durable ev source sent)) :
    ∃ t, ∀ i, healthy i = true → ∀ later ≥ t, durable ev i later = latest := by
  refine repair_converges valid latest survives atCut quiet (fun target up => ?_)
  obtain ⟨sent, arrived, fresh, later, offer, applied⟩ :=
    deliveryFair target up (sweep_offers_repeat ev source target slots laterSlots worker)
  exact ⟨sent, arrived, durable ev source sent, fresh, later, offer, applied⟩

/-- A finite collection of keys, each with a surviving source and fair repair,
    reaches one cutoff at which all of its healthy replicas have caught up. -/
theorem repair_all_keys (keyCount : Nat) (ev : Fin keyCount → Schedule n)
    (latest : Fin keyCount → Entry) (healthy : Fin n → Bool)
    (perKey : ∀ k, ∃ t, ∀ i, healthy i = true → ∀ later ≥ t, durable (ev k) i later = latest k) :
    ∃ t, ∀ k i, healthy i = true → ∀ later ≥ t, durable (ev k) i later = latest k := by
  obtain ⟨stop, ready⟩ := finite_deadline (List.finRange keyCount)
    (fun k t => ∀ i, healthy i = true → durable (ev k) i t = latest k) (by
      intro k _
      obtain ⟨t, eventually⟩ := perKey k
      exact ⟨t, fun later after i h => eventually i h later after⟩)
  exact ⟨stop, fun k i h later after => ready k (mem_members k) later after i h⟩

end Repair

section Example

private def twoVotes {α : Type} (a : Fin 3) (x : α) (b : Fin 3) (y : α) : Votes 3 α :=
  fun i => if i = a then some x else if i = b then some y else none

private def emptyPut : Entry := ⟨4, some []⟩
private def deletion : Entry := ⟨7, none⟩
private def newPut : Entry := ⟨10, some [43]⟩

/-- Two overlapping mutations at writer 0, then crash/reopen, read-back of a timed-out
    Put, a successful Delete and replacement Put, a fast read, and idle-time repair. -/
def exampleLog : List (Event 3) :=
  [ .invoke 0 (.mutate (some [])), .invoke 0 (.mutate none),
    .sample 0 0 initial, .sample 0 1 initial, .sample 1 1 initial, .sample 1 2 initial,
    .select ⟨0, 0, .mutate (some []), twoVotes 0 (2, initial) 1 (3, initial), 1⟩,
    .select ⟨1, 0, .mutate none, twoVotes 1 (4, initial) 2 (5, initial), 2⟩,
    .apply 6 0 emptyPut, .timeout 0, .crash 0, .reopen 0,
    .invoke 1 .get, .sample 12 0 emptyPut, .sample 12 1 initial,
    .select ⟨12, 1, .get, twoVotes 0 (13, emptyPut) 1 (14, initial), 0⟩,
    .apply 15 1 emptyPut, .apply 15 2 emptyPut, .succeed 15 (.applied (twoVotes 1 16 2 17)),
    .apply 7 0 deletion, .apply 7 1 deletion, .succeed 7 (.applied (twoVotes 0 19 1 20)),
    .apply 6 0 emptyPut,
    .invoke 0 (.mutate (some [43])), .sample 23 0 deletion, .sample 23 1 deletion,
    .select ⟨23, 0, .mutate (some [43]), twoVotes 0 (24, deletion) 1 (25, deletion), 3⟩,
    .apply 26 1 newPut, .apply 26 2 newPut, .succeed 26 (.applied (twoVotes 1 27 2 28)),
    .apply 7 1 deletion,
    .invoke 2 .get, .sample 31 1 newPut, .sample 31 2 newPut,
    .select ⟨31, 2, .get, twoVotes 1 (32, newPut) 2 (33, newPut), 0⟩,
    .succeed 34 .fast,
    .repairSend 1 0 newPut, .repairApply 36 0 newPut, .repairApply 36 0 newPut ]

theorem example_accepted : Accepted (events exampleLog) 10 :=
  finite_checker_sound exampleLog 10 (by decide)

theorem example_rejects_tag_exhaustion : ¬ ValidAt (events exampleLog) 9 26 := by
  decide

theorem example_outcomes :
    response (events exampleLog) exampleLog.length 6 = none ∧
      response (events exampleLog) exampleLog.length 15 = some 18 ∧
      (operation (events exampleLog) 0 exampleLog.length 15).entry.payload = some [] ∧
      response (events exampleLog) exampleLog.length 7 = some 21 ∧
      durable (events exampleLog) 0 23 = deletion ∧
      reservation (events exampleLog) 0 12 = 2 ∧
      durable (events exampleLog) 1 31 = newPut ∧
      response (events exampleLog) exampleLog.length 34 = some 35 ∧
      durable (events exampleLog) 0 36 = deletion ∧
      (∀ i, durable (events exampleLog) i exampleLog.length = newPut) := by
  decide

theorem example_pending_put_is_kept :
    (toRun exampleLog 10 0 example_accepted).Kept ⟨6, by decide⟩ :=
  Or.inr ⟨by decide, ⟨15, by decide⟩, 18, by decide, by decide, by decide⟩

private def deleteRepairLog : List (Event 3) :=
  exampleLog.take 23 ++ [.repairSend 0 2 deletion, .repairApply 23 2 deletion]

theorem tombstone_repair_example :
    Accepted (events deleteRepairLog) 10 ∧
      (∀ i, durable (events deleteRepairLog) i deleteRepairLog.length = deletion) :=
  ⟨finite_checker_sound deleteRepairLog 10 (by decide), by decide⟩

end Example

end Knot.Protocol
