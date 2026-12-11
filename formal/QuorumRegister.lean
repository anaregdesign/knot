import Std

/-!
# A fixed-membership, multi-writer atomic register

Time is a logical step index, not a physical clock. The model describes one
`(Keyspace, key)`. Network scheduling chooses deliveries, query snapshots, and
acknowledgments. A replica's state is its durable state.
-/

namespace Knot

structure Quorum (n : Nat) where
  member : Fin n → Bool
  majority : n < 2 * ((List.finRange n).filter member).length

private theorem disjoint_count {α : Type} (xs : List α) (a b : α → Bool)
    (disjoint : ∀ i ∈ xs, ¬ (a i = true ∧ b i = true)) :
    (xs.filter a).length + (xs.filter b).length ≤ xs.length := by
  induction xs with
  | nil => simp
  | cons i xs ih =>
    have tail := ih (fun j hj => disjoint j (List.mem_cons_of_mem _ hj))
    have head := disjoint i (List.mem_cons_self ..)
    cases ha : a i <;> cases hb : b i <;> simp [ha, hb] at head ⊢ <;> omega

theorem Quorum.intersects (a b : Quorum n) :
    ∃ i, a.member i = true ∧ b.member i = true := by
  by_cases h : ∃ i, a.member i = true ∧ b.member i = true
  · exact h
  · have bound := disjoint_count (List.finRange n) a.member b.member
      (fun i _ both => h ⟨i, both⟩)
    rw [List.length_finRange] at bound
    have ha := a.majority
    have hb := b.majority
    omega

/-- Zero is reserved for the initial state. The encoding orders (round, writer ID). -/
def orderTag (writer : Fin n) (round : Nat) : Nat :=
  round * n + writer.val + 1

theorem orderTag_injective {a b : Fin n} {r s : Nat}
    (same : orderTag a r = orderTag b s) : a = b ∧ r = s := by
  have block_lt (x y : Fin n) (p q : Nat) (lt : p < q) :
      orderTag x p < orderTag y q := by
    have blocks := Nat.mul_le_mul_right n (Nat.succ_le_of_lt lt)
    rw [Nat.succ_mul] at blocks
    have within := x.isLt
    unfold orderTag
    omega
  have rounds : r = s := by
    have ha : ¬ r < s := fun h => (Nat.ne_of_lt (block_lt a b r s h)) same
    have hb : ¬ s < r := fun h => (Nat.ne_of_lt (block_lt b a s r h)) same.symm
    omega
  refine ⟨Fin.ext ?_, rounds⟩
  rw [rounds] at same
  unfold orderTag at same
  omega

def nextRound (n observed reserved : Nat) : Nat :=
  max (observed / n) reserved + 1

theorem nextRound_larger (writer : Fin n) (observed reserved : Nat) :
    reserved < nextRound n observed reserved ∧
      observed < orderTag writer (nextRound n observed reserved) := by
  have positive : 0 < n := Nat.zero_lt_of_lt writer.isLt
  have reservedLt : reserved < nextRound n observed reserved :=
    Nat.lt_succ_of_le (Nat.le_max_right _ _)
  have quotientLt : observed / n < nextRound n observed reserved :=
    Nat.lt_succ_of_le (Nat.le_max_left _ _)
  have observedLt := (Nat.div_lt_iff_lt_mul positive).mp quotientLt
  exact ⟨reservedLt, Nat.lt_of_lt_of_le observedLt (by unfold orderTag; omega)⟩

structure Entry where
  tag : Nat
  payload : Option (List UInt8)
  deriving DecidableEq

def initial : Entry := ⟨0, none⟩

/-- Receive an existing entry; neither duplicates nor stale messages change the register. -/
def install (stored incoming : Entry) : Entry :=
  if stored.tag < incoming.tag then incoming else stored

theorem install_older {stored incoming : Entry} (older : incoming.tag ≤ stored.tag) :
    install stored incoming = stored := by
  simp [install, Nat.not_lt_of_ge older]

theorem install_at_least (stored incoming : Entry) :
    stored.tag ≤ (install stored incoming).tag ∧
      incoming.tag ≤ (install stored incoming).tag := by
  unfold install
  split <;> simp_all <;> omega

theorem install_replay (stored incoming : Entry) :
    install (install stored incoming) incoming = install stored incoming :=
  install_older (install_at_least stored incoming).2

def replicaState (deliver : Nat → Fin n → Option Entry) (i : Fin n) : Nat → Entry
  | 0 => initial
  | t + 1 =>
    match deliver t i with
    | none => replicaState deliver i t
    | some e => install (replicaState deliver i t) e

theorem replica_monotone (deliver : Nat → Fin n → Option Entry) (i : Fin n)
    {a b : Nat} (order : a ≤ b) :
    (replicaState deliver i a).tag ≤ (replicaState deliver i b).tag := by
  induction order with
  | refl => exact Nat.le_refl _
  | @step t _ ih =>
    apply Nat.le_trans ih
    cases msg : deliver t i with
    | none => simp [replicaState, msg]
    | some e => simpa [replicaState, msg] using (install_at_least (replicaState deliver i t) e).1

inductive Kind where
  | write
  | read
  deriving DecidableEq

structure Operation (n : Nat) where
  kind : Kind
  start : Nat
  selected : Nat
  response : Option Nat
  entry : Entry
  writer : Fin n
  round : Nat

structure Samples (n : Nat) where
  quorum : Quorum n
  time : Fin n → Nat

def HasOrigin (ops : Fin m → Operation n) (time : Nat) (e : Entry) : Prop :=
  e = initial ∨ ∃ w, (ops w).kind = .write ∧ (ops w).selected ≤ time ∧ (ops w).entry = e

structure Run (n m : Nat) where
  op : Fin m → Operation n
  deliver : Nat → Fin n → Option Entry
  provenance : ∀ t i e, deliver t i = some e → HasOrigin op t e
  tagAllocated : ∀ o, (op o).kind = .write → (op o).entry.tag = orderTag (op o).writer (op o).round
  reservationUnique : ∀ a b, (op a).kind = .write → (op b).kind = .write →
    (op a).writer = (op b).writer → (op a).round = (op b).round → a = b
  query : Fin m → Samples n
  queryTime : ∀ o i, (query o).quorum.member i = true →
    (op o).start ≤ (query o).time i ∧ (query o).time i ≤ (op o).selected
  queryBound : ∀ o i, (query o).quorum.member i = true →
    if (op o).kind = .write then (replicaState deliver i ((query o).time i)).tag < (op o).entry.tag
    else (replicaState deliver i ((query o).time i)).tag ≤ (op o).entry.tag
  readWitness : ∀ o, (op o).kind = .read →
    ∃ i, (query o).quorum.member i = true ∧ replicaState deliver i ((query o).time i) = (op o).entry
  responseRule : ∀ o t, (op o).response = some t → (op o).selected ≤ t ∧
    ((∃ ack : Samples n, ∀ i, ack.quorum.member i = true →
        (op o).selected ≤ ack.time i ∧ ack.time i ≤ t ∧
          (op o).entry.tag ≤ (replicaState deliver i (ack.time i)).tag) ∨
      ((op o).kind = .read ∧ ∀ i, (query o).quorum.member i = true →
        (replicaState deliver i ((query o).time i)).tag = (op o).entry.tag))

namespace Run

variable (run : Run n m)

theorem write_positive {o : Fin m} (write : (run.op o).kind = .write) :
    0 < (run.op o).entry.tag := by
  rw [run.tagAllocated o write]
  unfold orderTag
  omega

theorem writes_unique {a b : Fin m} (wa : (run.op a).kind = .write) (wb : (run.op b).kind = .write)
    (same : (run.op a).entry.tag = (run.op b).entry.tag) : a = b := by
  rw [run.tagAllocated a wa, run.tagAllocated b wb] at same
  exact run.reservationUnique a b wa wb (orderTag_injective same).1 (orderTag_injective same).2

theorem state_origin (i : Fin n) (t : Nat) : HasOrigin run.op t (replicaState run.deliver i t) := by
  have later {t : Nat} {e : Entry} (h : HasOrigin run.op t e) : HasOrigin run.op (t + 1) e := by
    rcases h with initialEq | ⟨w, hw, time, he⟩
    · exact Or.inl initialEq
    · exact Or.inr ⟨w, hw, by omega, he⟩
  induction t with
  | zero => exact Or.inl rfl
  | succ t ih =>
    cases msg : run.deliver t i with
    | none => simpa [replicaState, msg] using later ih
    | some e =>
      simp only [replicaState, msg, install]
      split
      · exact later (run.provenance t i e msg)
      · exact later ih

theorem same_tag_same_entry {a b : Entry} {ta tb : Nat}
    (ha : HasOrigin run.op ta a) (hb : HasOrigin run.op tb b) (same : a.tag = b.tag) : a = b := by
  rcases ha with rfl | ⟨wa, hwa, _, ea⟩ <;> rcases hb with rfl | ⟨wb, hwb, _, eb⟩
  · rfl
  · rw [← eb] at same
    have positive := run.write_positive hwb
    change 0 = (run.op wb).entry.tag at same
    omega
  · rw [← ea] at same
    have positive := run.write_positive hwa
    change (run.op wa).entry.tag = 0 at same
    omega
  · rw [← ea, ← eb] at same ⊢
    rw [run.writes_unique hwa hwb same]

theorem read_origin {o : Fin m} (read : (run.op o).kind = .read) :
    HasOrigin run.op (run.op o).selected (run.op o).entry := by
  obtain ⟨i, member, seen⟩ := run.readWitness o read
  have origin := run.state_origin i ((run.query o).time i)
  rw [seen] at origin
  rcases origin with initialEq | ⟨w, write, selected, eq⟩
  · exact Or.inl initialEq
  · exact Or.inr ⟨w, write, Nat.le_trans selected (run.queryTime o i member).2, eq⟩

theorem invocation_before_selection (o : Fin m) : (run.op o).start ≤ (run.op o).selected := by
  obtain ⟨i, member, _⟩ := (run.query o).quorum.intersects (run.query o).quorum
  exact Nat.le_trans (run.queryTime o i member).1 (run.queryTime o i member).2

/-- A unanimous fresh query already gives a majority floor, even without a write-back. -/
theorem unanimous_certifies (o : Fin m) {t : Nat} (chosen : (run.op o).selected ≤ t)
    (unanimous : ∀ i, (run.query o).quorum.member i = true →
      (replicaState run.deliver i ((run.query o).time i)).tag = (run.op o).entry.tag) :
    ∀ i, (run.query o).quorum.member i = true → (run.op o).entry.tag ≤ (replicaState run.deliver i t).tag := by
  intro i member
  rw [← unanimous i member]
  exact replica_monotone run.deliver i (Nat.le_trans (run.queryTime o i member).2 chosen)

theorem response_certifies {o : Fin m} {t : Nat} (response : (run.op o).response = some t) :
    ∃ q : Quorum n, ∀ i, q.member i = true → (run.op o).entry.tag ≤ (replicaState run.deliver i t).tag := by
  obtain ⟨chosen, ack | ⟨_, unanimous⟩⟩ := run.responseRule o t response
  · obtain ⟨samples, bound⟩ := ack
    refine ⟨samples.quorum, fun i member => ?_⟩
    obtain ⟨_, before, tag⟩ := bound i member
    exact Nat.le_trans tag (replica_monotone run.deliver i before)
  · exact ⟨(run.query o).quorum, run.unanimous_certifies o chosen unanimous⟩

theorem later_tag {a b : Fin m} {t : Nat} (response : (run.op a).response = some t)
    (later : t < (run.op b).start) :
    (run.op a).entry.tag ≤ (run.op b).entry.tag ∧
      ((run.op b).kind = .write → (run.op a).entry.tag < (run.op b).entry.tag) := by
  obtain ⟨qa, durable⟩ := run.response_certifies response
  obtain ⟨i, inA, inB⟩ := qa.intersects (run.query b).quorum
  have laterSample := Nat.le_trans (Nat.le_of_lt later) (run.queryTime b i inB).1
  have floor := Nat.le_trans (durable i inA) (replica_monotone run.deliver i laterSample)
  have bound := run.queryBound b i inB
  by_cases write : (run.op b).kind = .write
  · simp [write] at bound
    have lt := Nat.lt_of_le_of_lt floor bound
    exact ⟨Nat.le_of_lt lt, fun _ => lt⟩
  · simp [write] at bound
    exact ⟨Nat.le_trans floor bound, fun hw => False.elim (write hw)⟩

/-- Keep every successful operation and complete only pending writes observed by successful reads. -/
def Kept (o : Fin m) : Prop :=
  (∃ t, (run.op o).response = some t) ∨
    ((run.op o).kind = .write ∧ ∃ r t, (run.op r).kind = .read ∧
      (run.op r).response = some t ∧ (run.op r).entry.tag = (run.op o).entry.tag)

def kindRank (kind : Kind) : Nat := match kind with
  | .write => 0
  | .read => 1

/-- Tag order; the originating write precedes reads of its tag. Read ties follow invocation order. -/
def Before (a b : Fin m) : Prop :=
  (run.op a).entry.tag < (run.op b).entry.tag ∨ (run.op a).entry.tag = (run.op b).entry.tag ∧
    (kindRank (run.op a).kind < kindRank (run.op b).kind ∨
      kindRank (run.op a).kind = kindRank (run.op b).kind ∧
        ((run.op a).start < (run.op b).start ∨ (run.op a).start = (run.op b).start ∧ a.val < b.val))

theorem before_trans {a b c : Fin m} (ab : run.Before a b) (bc : run.Before b c) :
    run.Before a c := by
  unfold Before at *
  rcases ab with tag | ⟨tag, kind | ⟨kind, start | ⟨start, id⟩⟩⟩ <;>
    rcases bc with tag' | ⟨tag', kind' | ⟨kind', start' | ⟨start', id'⟩⟩⟩
  all_goals first
    | exact Or.inl (by omega)
    | exact Or.inr ⟨by omega, Or.inl (by omega)⟩
    | exact Or.inr ⟨by omega, Or.inr ⟨by omega, Or.inl (by omega)⟩⟩
    | exact Or.inr ⟨by omega, Or.inr ⟨by omega, Or.inr ⟨by omega, by omega⟩⟩⟩

theorem before_irrefl (o : Fin m) : ¬ run.Before o o := by
  unfold Before
  omega

theorem before_total {a b : Fin m} (different : a ≠ b) : run.Before a b ∨ run.Before b a := by
  rcases Nat.lt_trichotomy (run.op a).entry.tag (run.op b).entry.tag with lt | tag | gt
  · exact Or.inl (Or.inl lt)
  · rcases Nat.lt_trichotomy (kindRank (run.op a).kind) (kindRank (run.op b).kind) with lt | kind | gt
    · exact Or.inl (Or.inr ⟨tag, Or.inl lt⟩)
    · rcases Nat.lt_trichotomy (run.op a).start (run.op b).start with lt | start | gt
      · exact Or.inl (Or.inr ⟨tag, Or.inr ⟨kind, Or.inl lt⟩⟩)
      · rcases Nat.lt_trichotomy a.val b.val with lt | eq | gt
        · exact Or.inl (Or.inr ⟨tag, Or.inr ⟨kind, Or.inr ⟨start, lt⟩⟩⟩)
        · exact False.elim (different (Fin.ext eq))
        · exact Or.inr (Or.inr ⟨tag.symm, Or.inr ⟨kind.symm, Or.inr ⟨start.symm, gt⟩⟩⟩)
      · exact Or.inr (Or.inr ⟨tag.symm, Or.inr ⟨kind.symm, Or.inl gt⟩⟩)
    · exact Or.inr (Or.inr ⟨tag.symm, Or.inl gt⟩)
  · exact Or.inr (Or.inl gt)

theorem respects_real_time {a b : Fin m} {t : Nat} (response : (run.op a).response = some t)
    (later : t < (run.op b).start) : run.Before a b := by
  obtain ⟨notLower, writeHigher⟩ := run.later_tag response later
  by_cases higher : (run.op a).entry.tag < (run.op b).entry.tag
  · exact Or.inl higher
  have same : (run.op a).entry.tag = (run.op b).entry.tag := by omega
  have read : (run.op b).kind = .read := by
    cases hb : (run.op b).kind with
    | read => rfl
    | write => exact False.elim (higher (writeHigher hb))
  refine Or.inr ⟨same, ?_⟩
  have started := run.invocation_before_selection a
  have selected := (run.responseRule a t response).1
  cases (run.op a).kind <;> simp [kindRank, read] <;> omega

/-- A read is initial with no preceding write, or returns exactly the last preceding write. -/
def LegalRead (r : Fin m) : Prop :=
  ((run.op r).entry = initial ∧
    ∀ w, run.Kept w → (run.op w).kind = .write → ¬ run.Before w r) ∨
  (∃ w, run.Kept w ∧ (run.op w).kind = .write ∧ run.Before w r ∧
    (run.op w).entry = (run.op r).entry ∧
    ∀ x, run.Kept x → (run.op x).kind = .write → run.Before x r → x = w ∨ run.Before x w)

theorem read_is_legal {r : Fin m} (read : (run.op r).kind = .read) {t : Nat}
    (response : (run.op r).response = some t) : run.LegalRead r := by
  rcases run.read_origin read with initialEq | ⟨w, write, _, entryEq⟩
  · refine Or.inl ⟨initialEq, fun w _ hw before => ?_⟩
    have positive := run.write_positive hw
    unfold Before at before
    rw [initialEq] at before
    change (run.op w).entry.tag < 0 ∨ (run.op w).entry.tag = 0 ∧ _ at before
    omega
  · have same := congrArg Entry.tag entryEq
    have kept : run.Kept w := Or.inr ⟨write, r, t, read, response, same.symm⟩
    have before : run.Before w r :=
      Or.inr ⟨same, Or.inl (by simp [kindRank, write, read])⟩
    refine Or.inr ⟨w, kept, write, before, entryEq, fun x _ hx earlier => ?_⟩
    unfold Before at earlier
    by_cases eq : (run.op x).entry.tag = (run.op w).entry.tag
    · exact Or.inl (run.writes_unique hx write eq)
    · exact Or.inr (Or.inl (by omega))

private def keptBool (o : Fin m) : Bool :=
  (run.op o).response.isSome ||
    (decide ((run.op o).kind = .write) && (List.finRange m).any fun r =>
      decide ((run.op r).kind = .read) && (run.op r).response.isSome &&
        decide ((run.op r).entry.tag = (run.op o).entry.tag))

private theorem keptBool_spec (o : Fin m) : run.keptBool o = true ↔ run.Kept o := by
  have inRange (r : Fin m) : r ∈ List.finRange m := List.mem_ofFn.mpr ⟨r, rfl⟩
  simp only [keptBool, Kept, Bool.or_eq_true, Bool.and_eq_true, decide_eq_true_eq,
    Option.isSome_iff_exists, List.any_eq_true, inRange, true_and]
  constructor
  · intro h
    rcases h with response | ⟨write, r, ⟨read, t, response⟩, tag⟩
    · exact Or.inl response
    · exact Or.inr ⟨write, r, t, read, response, tag⟩
  · intro h
    rcases h with response | ⟨write, r, t, read, response, tag⟩
    · exact Or.inl response
    · exact Or.inr ⟨write, r, ⟨read, t, response⟩, tag⟩

private instance (a b : Fin m) : Decidable (run.Before a b) := by
  unfold Before
  infer_instance

private def leBool (a b : Fin m) : Bool :=
  decide (a = b ∨ run.Before a b)

def linearization : List (Fin m) :=
  ((List.finRange m).filter run.keptBool).mergeSort run.leBool

private theorem mem_linearization (o : Fin m) : o ∈ run.linearization ↔ run.Kept o := by
  have mem : o ∈ List.finRange m := List.mem_ofFn.mpr ⟨o, rfl⟩
  simp [linearization, mem, run.keptBool_spec]

private theorem sorted_linearization : run.linearization.Pairwise run.Before := by
  have ordered := List.sorted_mergeSort (le := run.leBool)
    (fun a b c ab bc => by
      simp [leBool] at ab bc ⊢
      rcases ab with rfl | ab
      · exact bc
      · rcases bc with rfl | bc
        · exact Or.inr ab
        · exact Or.inr (run.before_trans ab bc))
    (fun a b => by
      by_cases eq : a = b
      · simp [leBool, eq]
      · rcases run.before_total eq with ab | ba
        · simp [leBool, ab]
        · simp [leBool, ba])
    ((List.finRange m).filter run.keptBool)
  have rangeUnique : (List.finRange m).Nodup := by
    rw [List.nodup_iff_pairwise_ne, List.pairwise_iff_getElem]
    intro i j _ _ lt same
    have sameIndex := congrArg Fin.val same
    simpa using Nat.ne_of_lt lt (by simpa using sameIndex)
  have filteredUnique := (List.filter_sublist (p := run.keptBool)).nodup rangeUnique
  have unique := (List.mergeSort_perm _ run.leBool).symm.nodup filteredUnique
  exact ordered.imp₂ (fun a b le ne => by
    have eqOrBefore : a = b ∨ run.Before a b := by simpa [leBool] using le
    exact eqOrBefore.resolve_left ne) unique

/-- A legal sequential completion of every finite well-formed run, in real-time order. -/
theorem linearizable :
    ∃ seq : List (Fin m), (∀ o, o ∈ seq ↔ run.Kept o) ∧ seq.Pairwise run.Before ∧
      (∀ a b t, (run.op a).response = some t → t < (run.op b).start → run.Before a b) ∧
      (∀ r, r ∈ seq → (run.op r).kind = .read → run.LegalRead r) := by
  refine ⟨run.linearization, run.mem_linearization, run.sorted_linearization,
    fun _ _ _ response later => run.respects_real_time response later, ?_⟩
  intro r member read
  rcases (run.mem_linearization r).mp member with ⟨_, response⟩ | ⟨write, _⟩
  · exact run.read_is_legal read response
  · rw [read] at write
    contradiction

end Run

section Counterexamples

private def earlyPut : Entry := ⟨1, some [42]⟩
private def tombstone : Entry := ⟨2, none⟩
private def laterPut : Entry := ⟨3, some [43]⟩

theorem delayed_mutations_and_replay :
    install tombstone earlyPut = tombstone ∧ install laterPut tombstone = laterPut ∧
      install tombstone tombstone = tombstone := by
  decide

theorem forgetting_tombstone_resurrects_value :
    install tombstone earlyPut = tombstone ∧ install initial earlyPut = earlyPut := by
  decide

private def partialWrite (t : Nat) (i : Fin 3) : Option Entry :=
  if t = 0 ∧ i.val = 0 then some earlyPut else none

private def firstTwo : Quorum 3 := ⟨fun i => i.val < 2, by decide⟩
private def lastTwo : Quorum 3 := ⟨fun i => 0 < i.val, by decide⟩

private def seesMaxAt (deliver : Nat → Fin n → Option Entry) (q : Quorum n) (t : Nat) (e : Entry) : Prop :=
  (∀ i, q.member i = true → (replicaState deliver i t).tag ≤ e.tag) ∧
    ∃ i, q.member i = true ∧ replicaState deliver i t = e

/-- Replica 0 has a partial write. A first read could return at step 2 without write-back;
    a second read at step 3 would then miss it, even though its query intersects the first. -/
theorem skipping_writeback_on_a_mixed_quorum_is_unsafe :
    seesMaxAt partialWrite firstTwo 1 earlyPut ∧
      seesMaxAt partialWrite lastTwo 3 initial := by
  unfold seesMaxAt
  decide

end Counterexamples

end Knot
