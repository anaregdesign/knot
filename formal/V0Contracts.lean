import Protocol

namespace Knot.V0

abbrev Bytes := List UInt8

def keyspaceLimit : Nat := 255
def keyLimit : Nat := 64 * 1024
def valueLimit : Nat := 1024 * 1024
def messageLimit : Nat := 2 * 1024 * 1024

structure Key where
  space : Bytes
  key : Bytes
  deriving DecidableEq

def Key.withinBounds (k : Key) : Prop :=
  0 < k.space.length ∧ k.space.length ≤ keyspaceLimit ∧ k.key.length ≤ keyLimit

instance (k : Key) : Decidable k.withinBounds :=
  inferInstanceAs (Decidable (_ ∧ _ ∧ _))

inductive WireState where
  | value (bytes : Bytes)
  | absent
  deriving DecidableEq

def encodeState : Option Bytes → WireState
  | some bytes => .value bytes
  | none => .absent

def decodeState : Option WireState → Option (Option Bytes)
  | none => none
  | some (.value bytes) => some (some bytes)
  | some .absent => some none

theorem read_state_roundtrip (bytes : Option Bytes) :
    decodeState (some (encodeState bytes)) = some bytes := by
  cases bytes <;> rfl

theorem unset_is_not_absent : decodeState none ≠ decodeState (some .absent) := by decide

def admitRead (messageBytes : Nat) (state : Option WireState) : Option (Option Bytes) :=
  if messageBytes ≤ messageLimit then
    match state with
    | some (.value bytes) => if bytes.length ≤ valueLimit then some (some bytes) else none
    | _ => decodeState state
  else none

theorem read_admission_roundtrip (messageBytes : Nat) (payload : Option Bytes) :
    admitRead messageBytes (some (encodeState payload)) = some payload ↔
      messageBytes ≤ messageLimit ∧ ∀ bytes, payload = some bytes → bytes.length ≤ valueLimit := by
  cases payload with
  | none =>
    by_cases fits : messageBytes ≤ messageLimit <;>
      simp [admitRead, encodeState, decodeState, fits]
  | some bytes =>
    by_cases fits : messageBytes ≤ messageLimit <;>
      by_cases value : bytes.length ≤ valueLimit <;>
      simp [admitRead, encodeState, fits, value]

theorem read_admission_rejects_unset (messageBytes : Nat) : admitRead messageBytes none = none := by
  simp [admitRead, decodeState]

/-- Binary field 100 has a two-byte tag. Each of the two constructed payload
    lengths takes three varint bytes, so their complete sizes differ by one. -/
theorem padded_message_boundary (known : Nat) (minKnown : 2 ≤ known)
    (room : known + 5 + 2 ^ 14 ≤ messageLimit) :
    let padding := messageLimit - known - 5
    2 ^ 14 ≤ padding ∧ padding + 1 < 2 ^ 21 ∧
      known + 2 + 3 + padding = messageLimit ∧
      known + 2 + 3 + (padding + 1) = messageLimit + 1 := by
  have fits := Nat.le_trans (Nat.le_add_right (known + 5) (2 ^ 14)) room
  have total : messageLimit - known - 5 + (known + 5) = messageLimit := by
    rw [Nat.sub_sub, Nat.sub_add_cancel fits]
  have threeBytes : 2 ^ 14 ≤ messageLimit - known - 5 := by
    rw [Nat.sub_sub]
    exact Nat.le_sub_of_add_le (by simpa [Nat.add_comm] using room)
  let padding := messageLimit - known - 5
  have forward : known + 5 + padding = messageLimit := (Nat.add_comm ..).trans total
  have header : 1 < known + 5 :=
    Nat.lt_of_lt_of_le (by decide : 1 < 2) (Nat.le_trans minKnown (Nat.le_add_right ..))
  have under : padding + 1 < messageLimit := total ▸ Nat.add_lt_add_left header padding
  change _ ∧ _ ∧ known + 5 + padding = _ ∧ known + 5 + (padding + 1) = _
  exact ⟨threeBytes, Nat.lt_of_lt_of_le under (by decide), forward,
    (Nat.add_assoc ..).symm.trans (congrArg (· + 1) forward)⟩

def tagLimit : Nat := 2 ^ 64 - 1

def wireEntryAllowed (e : Entry) : Prop :=
  e.tag ≤ tagLimit ∧ (e.tag = 0 → e.payload = none) ∧
    ∀ v, e.payload = some v → v.length ≤ valueLimit

theorem initial_is_absent {e : Entry} (valid : wireEntryAllowed e) (zero : e.tag = 0) :
    e = initial := by
  cases e
  change _ = 0 at zero
  simp only [wireEntryAllowed] at valid
  cases zero
  cases valid.2.1 rfl
  rfl

inductive Failure where
  | rejected
  | unknown
  deriving DecidableEq

def mutationFailure (dispatched : Bool) : Failure :=
  if dispatched then .unknown else .rejected

def clientFailure (trustedErrorDetail : Option Failure) : Failure :=
  trustedErrorDetail.getD .unknown

theorem rejected_means_not_dispatched (dispatched : Bool)
    (reported : mutationFailure dispatched = .rejected) : dispatched = false := by
  cases dispatched <;> simp_all [mutationFailure]

theorem lost_reply_is_unknown : clientFailure none = .unknown := rfl

section SchemaLayout

abbrev SchemaPath := List String

structure SchemaSource where
  name : SchemaPath
  imports : List SchemaPath
  source : Bytes

def underRoot (root : SchemaPath) (src : SchemaSource) : SchemaSource :=
  { src with name := root ++ src.name }

def relativeName : SchemaPath → SchemaPath → Option SchemaPath
  | [], name => some name
  | _ :: _, [] => none
  | dir :: root, first :: name =>
    if dir = first then relativeName root name else none

theorem relative_name_of_placed_source (root name : SchemaPath) :
    relativeName root (root ++ name) = some name := by
  induction root with
  | nil => rfl
  | cons dir rest ih => simpa [relativeName] using ih

def compilerInputs (root : SchemaPath) : List SchemaSource → Option (List SchemaSource)
  | [] => some []
  | src :: rest => do
    let name ← relativeName root src.name
    let files ← compilerInputs root rest
    pure ({ src with name } :: files)

theorem compiler_inputs_from_module (root : SchemaPath) (files : List SchemaSource) :
    compilerInputs root (files.map (underRoot root)) = some files := by
  induction files with
  | nil => rfl
  | cons src rest ih =>
    cases src
    simp [compilerInputs, underRoot, relative_name_of_placed_source, ih]

theorem relocated_schema_inputs (files : List SchemaSource) :
    compilerInputs ["pb"] (files.map (underRoot ["pb"])) =
      compilerInputs ["pb", "proto"] (files.map (underRoot ["pb", "proto"])) := by
  rw [compiler_inputs_from_module, compiler_inputs_from_module]

theorem relocated_descriptor_input (files : List SchemaSource) (compile : List SchemaSource → α) :
    (compilerInputs ["pb"] (files.map (underRoot ["pb"]))).map compile =
      (compilerInputs ["pb", "proto"] (files.map (underRoot ["pb", "proto"]))).map compile :=
  congrArg (Option.map compile) (relocated_schema_inputs files)

def generatedLocation (workspace out sourceRelativeFile : SchemaPath) : SchemaPath :=
  workspace ++ out ++ sourceRelativeFile

theorem relocated_generated_location (generatedFile : SchemaPath) :
    generatedLocation [] ["pb"] generatedFile = generatedLocation ["pb"] [] generatedFile := rfl

end SchemaLayout

section Storage

def encodeRecordKey (cls : UInt8) (k : Key) : Bytes :=
  cls :: UInt8.ofNat k.space.length :: (k.space ++ k.key)

def decodeRecordKey : Bytes → Option (UInt8 × Key)
  | cls :: size :: rest => some (cls, ⟨rest.take size.toNat, rest.drop size.toNat⟩)
  | _ => none

theorem storage_key_roundtrip (cls : UInt8) (k : Key) (bounds : k.withinBounds) :
    decodeRecordKey (encodeRecordKey cls k) = some (cls, k) := by
  have len : k.space.length < 256 := Nat.lt_succ_of_le bounds.2.1
  cases k
  simp [encodeRecordKey, decodeRecordKey, Nat.mod_eq_of_lt len]

theorem distinct_keyspaces_do_not_alias (cls : UInt8) (k other : Key)
    (bounds : k.withinBounds) (otherBounds : other.withinBounds) (distinct : k.space ≠ other.space) :
    encodeRecordKey cls k ≠ encodeRecordKey cls other := by
  intro same
  have decoded := congrArg decodeRecordKey same
  rw [storage_key_roundtrip cls k bounds, storage_key_roundtrip cls other otherBounds] at decoded
  exact distinct (congrArg Key.space (congrArg Prod.snd (Option.some.inj decoded)))

theorem admitted_record_fits (k : Key) (v : Bytes) (bounds : k.withinBounds)
    (value : v.length ≤ valueLimit) :
    64 + 2 + k.space.length + k.key.length + 9 + v.length ≤ messageLimit := by
  have space := bounds.2.1
  have key := bounds.2.2
  simp only [keyspaceLimit] at space
  simp only [keyLimit] at key
  simp only [valueLimit] at value
  simp only [messageLimit]
  omega

/-- The one-over fixture still fits the engine's 48-byte header. Rejection
    therefore exercises Knot's complete-record guard rather than Tarp's cap. -/
theorem record_budget_boundary (keySize : Nat) (fits : 64 + keySize ≤ messageLimit) :
    let payload := messageLimit - (64 + keySize)
    64 + keySize + payload = messageLimit ∧ 64 + keySize + (payload + 1) > messageLimit ∧
      48 + keySize + (payload + 1) ≤ messageLimit := by
  let payload := messageLimit - (64 + keySize)
  have full : 64 + keySize + payload = messageLimit :=
    (Nat.add_comm ..).trans (Nat.sub_add_cancel fits)
  refine ⟨full, ?_, ?_⟩
  · change messageLimit < 64 + keySize + (payload + 1)
    rw [← Nat.add_assoc, full]
    exact Nat.lt_succ_self _
  · calc
      48 + keySize + (payload + 1) = (48 + 1) + keySize + payload := by ac_rfl
      _ ≤ 64 + keySize + payload := Nat.add_le_add_right (Nat.add_le_add_right (by decide) _) _
      _ = messageLimit := full

def boundedTag (writer : Fin n) (observed reserved : Nat) : Option Nat :=
  let r := max (observed / n) reserved
  if r < (tagLimit - (writer.val + 1)) / n then some (orderTag writer (r + 1)) else none

theorem bounded_tag_is_fresh (writer : Fin n) (observed reserved tag : Nat)
    (memberFits : writer.val + 1 ≤ tagLimit) (admitted : boundedTag writer observed reserved = some tag) :
    observed < tag ∧ tag ≤ tagLimit ∧ reserved < nextRound n observed reserved := by
  dsimp [boundedTag] at admitted
  split at admitted
  next room =>
    have lt := nextRound_larger writer observed reserved
    cases admitted
    refine ⟨lt.2, ?_, lt.1⟩
    have le : (max (observed / n) reserved + 1) * n ≤ tagLimit - (writer.val + 1) :=
      (Nat.le_div_iff_mul_le (Nat.zero_lt_of_lt writer.isLt)).mp (Nat.succ_le_of_lt room)
    unfold orderTag
    omega
  next => contradiction

theorem exhausted_round_rejected (writer : Fin n) (observed reserved : Nat)
    (noRoom : (tagLimit - (writer.val + 1)) / n ≤ max (observed / n) reserved) :
    boundedTag writer observed reserved = none := by
  simp [boundedTag, Nat.not_lt_of_ge noRoom]

structure ReservationWindow where
  lastIssued : Nat
  ceiling : Nat
  retained : Bool
  deriving DecidableEq

def ReservationWindow.floor (w : ReservationWindow) : Nat :=
  if w.retained then w.lastIssued else w.ceiling

theorem ReservationWindow.issued_le_floor (w : ReservationWindow) (covered : w.lastIssued ≤ w.ceiling) :
    w.lastIssued ≤ w.floor := by
  unfold ReservationWindow.floor
  split
  · exact Nat.le_refl _
  · exact covered

def windowCeiling (writer : Fin n) (round : Nat) : Nat :=
  round + min 31 ((tagLimit - orderTag writer round) / n)

def claimWindow (writer : Fin n) (observed : Nat) (w : ReservationWindow) (published : Bool) :
    Option ReservationWindow :=
  let r := nextRound n observed w.floor
  if orderTag writer r ≤ tagLimit then
    if r ≤ w.ceiling then some ⟨r, w.ceiling, true⟩
    else if published then some ⟨r, windowCeiling writer r, true⟩ else none
  else none

private theorem claim_window_cases (writer : Fin n) (observed : Nat)
    (w next : ReservationWindow) (published : Bool)
    (claimed : claimWindow writer observed w published = some next) :
    next.lastIssued = nextRound n observed w.floor ∧ orderTag writer next.lastIssued ≤ tagLimit ∧
      ((next.lastIssued ≤ w.ceiling ∧ next.ceiling = w.ceiling) ∨
        (w.ceiling < next.lastIssued ∧ published = true ∧ next.ceiling = windowCeiling writer next.lastIssued)) := by
  dsimp [claimWindow] at claimed
  split at claimed
  next fits =>
    split at claimed
    next covered =>
      cases claimed
      exact ⟨rfl, fits, Or.inl ⟨covered, rfl⟩⟩
    next uncovered =>
      split at claimed
      next publishedOK =>
        cases claimed
        exact ⟨rfl, fits, Or.inr ⟨Nat.lt_of_not_ge uncovered, publishedOK, rfl⟩⟩
      next => contradiction
  next => contradiction

theorem claimed_window_is_fresh (writer : Fin n) (observed : Nat) (w next : ReservationWindow)
    (covered : w.lastIssued ≤ w.ceiling) (bounded : orderTag writer w.ceiling ≤ tagLimit)
    (published : Bool) (claimed : claimWindow writer observed w published = some next) :
    w.lastIssued < next.lastIssued ∧ observed < orderTag writer next.lastIssued ∧
      next.lastIssued ≤ next.ceiling ∧ w.ceiling ≤ next.ceiling ∧ orderTag writer next.ceiling ≤ tagLimit := by
  obtain ⟨round, fits, reused | refilled⟩ := claim_window_cases writer observed w next published claimed
  all_goals
    have advance := nextRound_larger writer observed w.floor
    rw [← round] at advance
    refine ⟨Nat.lt_of_le_of_lt (w.issued_le_floor covered) advance.1, advance.2, ?_⟩
  · rw [reused.2]
    exact ⟨reused.1, Nat.le_refl _, bounded⟩
  · have within : next.lastIssued ≤ windowCeiling writer next.lastIssued := Nat.le_add_right _ _
    rw [refilled.2.2]
    refine ⟨within, Nat.le_trans (Nat.le_of_lt refilled.1) within, ?_⟩
    let remaining := tagLimit - orderTag writer next.lastIssued
    have added : min 31 (remaining / n) * n ≤ remaining :=
      Nat.le_trans (Nat.mul_le_mul_right n (Nat.min_le_right 31 (remaining / n))) (Nat.div_mul_le_self ..)
    unfold windowCeiling
    unfold remaining at added
    unfold orderTag at added fits ⊢
    rw [Nat.add_mul]
    omega

theorem refill_requires_durable_publication (writer : Fin n) (observed : Nat) (w next : ReservationWindow)
    (published : Bool) (claimed : claimWindow writer observed w published = some next)
    (refill : w.ceiling < next.lastIssued) : published = true := by
  rcases (claim_window_cases writer observed w next published claimed).2.2 with reused | refilled
  · exact False.elim (Nat.not_le_of_gt refill reused.1)
  · exact refilled.2.1

theorem discarded_window_skips_ceiling (writer : Fin n) (observed : Nat) (w next : ReservationWindow)
    (published : Bool) (claimed : claimWindow writer observed {w with retained := false} published = some next) :
    w.ceiling < next.lastIssued := by
  rw [(claim_window_cases writer observed {w with retained := false} next published claimed).1]
  simpa [ReservationWindow.floor] using (nextRound_larger writer observed w.ceiling).1

def claimConfirmedWindow (writer : Fin n) (observed : Nat) (w : ReservationWindow)
    (readCeiling : Option Nat) (published : Bool) : Option ReservationWindow :=
  if readCeiling = some w.ceiling then claimWindow writer observed w published else none

theorem confirmed_window_requires_storage (writer : Fin n) (observed : Nat) (w next : ReservationWindow)
    (readCeiling : Option Nat) (published : Bool)
    (claimed : claimConfirmedWindow writer observed w readCeiling published = some next) :
    readCeiling = some w.ceiling ∧ claimWindow writer observed w published = some next := by
  unfold claimConfirmedWindow at claimed
  split at claimed
  · exact ⟨by assumption, claimed⟩
  · contradiction

theorem reservation_window_refines (ev : Protocol.Schedule n) (t : Nat) (c : Protocol.Choice n)
    (w next : ReservationWindow) (readCeiling : Option Nat) (published : Bool)
    (prior : Protocol.reservation ev c.owner t ≤ w.lastIssued) (covered : w.lastIssued ≤ w.ceiling)
    (claimed : claimConfirmedWindow c.owner c.best.tag w readCeiling published = some next)
    (round : c.round = next.lastIssued) (selected : ev t = .select c)
    (write : c.request.kind = .write) :
    Protocol.validReservation ev tagLimit t c ∧ Protocol.reservation ev c.owner (t + 1) ≤ next.lastIssued := by
  have sourced := (confirmed_window_requires_storage c.owner c.best.tag w next readCeiling published claimed).2
  obtain ⟨chosen, fits, _⟩ := claim_window_cases c.owner c.best.tag w next published sourced
  have prev := Nat.le_trans prior (w.issued_le_floor covered)
  have floor_le : nextRound n c.best.tag (Protocol.reservation ev c.owner t) ≤ next.lastIssued := by
    rw [chosen]
    unfold nextRound
    omega
  have earlier := Nat.le_trans prev (Nat.le_of_lt (nextRound_larger c.owner c.best.tag w.floor).1)
  rw [← chosen] at earlier
  refine ⟨fun _ => ⟨by simpa [round] using floor_le, ?_⟩, ?_⟩
  · simpa [Protocol.tag_allocated c write, round] using fits
  · simp [Protocol.reservation, selected, write, round, Nat.max_eq_left earlier]

example : claimWindow (0 : Fin 3) 0 ⟨0, 0, false⟩ true = some ⟨1, 32, true⟩ ∧
    claimWindow (0 : Fin 3) 4 ⟨1, 32, true⟩ false = some ⟨2, 32, true⟩ := by
  decide

inductive Publication where
  | durable
  | notApplied
  | uncertain

def applyReceipt (old incoming : Entry) : Publication → Option Nat
  | .durable => some (install old incoming).tag
  | _ => none

theorem durable_ack_has_floor (old incoming : Entry) (pub : Publication) (tag : Nat)
    (ack : applyReceipt old incoming pub = some tag) : incoming.tag ≤ tag := by
  cases pub
  · cases ack
    exact (install_at_least old incoming).2
  · contradiction
  · contradiction

theorem ambiguous_publication_has_no_ack (old incoming : Entry) :
    applyReceipt old incoming .uncertain = none := rfl

def reopenAllowed (validated : Bool) (stored : Option Bytes) (expected : Bytes) : Bool :=
  validated && decide (stored = some expected)

theorem reopen_checks_marker (validated : Bool) (stored : Option Bytes) (expected : Bytes)
    (opened : reopenAllowed validated stored expected = true) :
    validated = true ∧ stored = some expected := by
  simpa [reopenAllowed] using opened

end Storage

section Transport

inductive Phase where
  | query
  | apply
  | repair
  deriving DecidableEq

structure Receipt (n : Nat) where
  authenticated : Fin n
  reported : Fin n
  coordinator : Fin n
  nonce : Nat
  phase : Phase
  deriving DecidableEq

def Receipt.matches (r : Receipt n) (peer sender : Fin n) (nonce : Nat) (phase : Phase) : Prop :=
  r.authenticated = peer ∧ r.reported = peer ∧ r.coordinator = sender ∧ r.nonce = nonce ∧ r.phase = phase

def checkedReceipt (r : Receipt n) (peer sender : Fin n) (nonce : Nat) (phase : Phase) : Bool :=
  decide (r.authenticated = peer ∧ r.reported = peer ∧ r.coordinator = sender ∧
    r.nonce = nonce ∧ r.phase = phase)

theorem checked_receipt_binding (r : Receipt n) (peer sender : Fin n) (nonce : Nat) (phase : Phase)
    (accepted : checkedReceipt r peer sender nonce phase = true) :
    r.matches peer sender nonce phase := by
  unfold Receipt.matches
  exact of_decide_eq_true accepted

theorem authenticated_votes_refine_query (ev : Protocol.Schedule n) (c : Protocol.Choice n)
    (t : Nat) (peer : Fin n) (r : Receipt n) (s : Nat) (e : Entry)
    (vote : c.votes peer = some (s, e))
    (checked : checkedReceipt r peer c.owner c.start .query = true)
    (time : c.start < s ∧ s < t)
    (snapshot : ev s = .sample r.nonce r.authenticated e) :
    Protocol.validVote ev c t peer := by
  obtain ⟨authenticated, _, _, token, _⟩ := checked_receipt_binding r peer c.owner c.start .query checked
  simp [Protocol.validVote, vote, time, snapshot, authenticated, token, Protocol.isSample]

theorem authenticated_receipts_refine_apply (ev : Protocol.Schedule n) (e : Entry)
    (votes : Protocol.Votes n Nat) (t selected : Nat) (peer sender : Fin n)
    (r : Receipt n) (s : Nat) (vote : votes peer = some s)
    (checked : checkedReceipt r peer sender selected .apply = true)
    (time : selected < s ∧ s < t)
    (publication : ev s = .apply r.nonce r.authenticated e) :
    Protocol.validReceipt ev selected e votes t peer := by
  obtain ⟨authenticated, _, _, token, _⟩ := checked_receipt_binding r peer sender selected .apply checked
  simp [Protocol.validReceipt, vote, time, publication, authenticated, token, Protocol.isApply]

def threshold (n : Nat) : Nat := n / 2 + 1

theorem v0_threshold_is_majority (n votes : Nat) (enough : threshold n ≤ votes) :
    n < 2 * votes := by
  unfold threshold at enough
  omega

def countedSlots (n : Nat) (valid : Nat → Bool) : List Nat :=
  (List.range n).filter valid

theorem counted_slots_are_distinct (n : Nat) (valid : Nat → Bool) :
    (countedSlots n valid).Nodup ∧ ∀ i, i ∈ countedSlots n valid ↔ i < n ∧ valid i = true := by
  have unique : (List.range n).Nodup := by
    induction n with
    | zero => simp
    | succ k ih =>
      rw [List.range_succ, List.nodup_append]
      exact ⟨ih, by simp, by simp [List.mem_range]; omega⟩
  exact ⟨List.filter_sublist.nodup unique, fun i => by simp [countedSlots]⟩

inductive MutationDetail where
  | unrelated | rejected | unknown | malformed
  deriving DecidableEq

def wireRejection (parsed : Bool) (details : List MutationDetail) : Bool :=
  parsed && decide (details.filter (· != .unrelated) = [.rejected])

theorem wire_rejection_requires_single_detail (parsed : Bool) (details : List MutationDetail)
    (known : wireRejection parsed details = true) :
    parsed = true ∧ details.filter (· != .unrelated) = [.rejected] := by
  simpa [wireRejection] using known

example : wireRejection true [.unrelated, .rejected] = true ∧
    wireRejection true [.rejected, .rejected] = false ∧
    wireRejection true [.rejected, .malformed] = false ∧
    wireRejection false [.rejected] = false := by decide

def retryable (kind : Kind) (unavailable : Bool) : Bool :=
  match kind with
  | .write => false
  | .read => unavailable

theorem mutations_never_retry (unavailable : Bool) : retryable .write unavailable = false := rfl

end Transport

section Maintenance

def scanPage (size turn : Nat) (xs : List α) : List α := (xs.drop (turn * size)).take size

theorem bounded_scan_covers_index (xs : List α) (size : Nat) (positive : 0 < size)
    (i : Fin xs.length) : ∃ page, xs[i.val] ∈ scanPage size page xs := by
  refine ⟨i.val / size, ?_⟩
  have modLt := Nat.mod_lt i.val positive
  have splitIndex := Nat.mod_add_div' i.val size
  have inPage : i.val % size < (scanPage size (i.val / size) xs).length := by
    simp [scanPage]
    omega
  have same : (scanPage size (i.val / size) xs)[i.val % size] = xs[i.val] := by
    simp only [scanPage, List.getElem_take, List.getElem_drop]
    congr 1
    omega
  rw [← same]
  exact List.getElem_mem inPage

theorem repair_keeps_tag_and_reservation (ev : Protocol.Schedule n) (limit t sent : Nat)
    (i : Fin n) (incoming : Entry) (valid : Protocol.Accepted ev limit)
    (step : ev t = .repairApply sent i incoming) :
    (∃ source, Protocol.durable ev source sent = incoming) ∧
      Protocol.durable ev i (t + 1) = install (Protocol.durable ev i t) incoming ∧
      Protocol.reservation ev i (t + 1) = Protocol.reservation ev i t := by
  have message := valid t
  simp only [Protocol.ValidAt, step] at message
  have delivered : Protocol.delivery ev t i = some incoming := by simp [Protocol.delivery, step]
  exact ⟨Protocol.repair_source (valid sent) message.2.1,
    Protocol.durable_apply delivered, by simp [Protocol.reservation, step]⟩

def mayProbe (retryAt now : Nat) (inFlight : Bool) : Bool :=
  decide (retryAt ≤ now) && !inFlight

theorem cooldown_allows_probe (failed interval : Nat) :
    mayProbe (failed + interval) (failed + interval) false = true := by
  simp [mayProbe]

def mayCompact (active idle needed free reserve live : Nat) : Bool :=
  decide (active = 0 ∧ needed ≤ idle ∧ reserve ≤ free ∧ live ≤ (free - reserve) / 2)

theorem maintenance_respects_headroom (active idle needed free reserve live : Nat)
    (admitted : mayCompact active idle needed free reserve live = true) :
    active = 0 ∧ needed ≤ idle ∧ reserve + 2 * live ≤ free := by
  unfold mayCompact at admitted
  obtain ⟨zero, quiet, enough, doubles⟩ := of_decide_eq_true admitted
  exact ⟨zero, quiet, by omega⟩

def assignRecord {κ α : Type} [DecidableEq κ] (live : κ → Option α) (write : κ × α) :
    κ → Option α :=
  fun key => if key = write.1 then some write.2 else live key

theorem checkpoint_preserves_committed_suffix {κ α : Type} [DecidableEq κ]
    (before : κ → Option α) (throughCut suffix : List (κ × α)) :
    (suffix.foldl assignRecord (throughCut.foldl assignRecord before)) =
      (throughCut ++ suffix).foldl assignRecord before := by rw [List.foldl_append]

theorem checkpoint_suffix_keeps_later_assignment {κ α : Type} [DecidableEq κ]
    (before : κ → Option α) (throughCut suffix : List (κ × α)) (key : κ) (value : α) :
    ((suffix ++ [(key, value)]).foldl assignRecord (throughCut.foldl assignRecord before)) key =
      some value := by simp [List.foldl_append, assignRecord]

end Maintenance

section Qualification

inductive HistoryStep where
  | write (value : Option Bytes)
  | read (result : Option Bytes)

def checkSequence (value : Option Bytes) : List HistoryStep → Bool
  | [] => true
  | .write next :: rest => checkSequence next rest
  | .read got :: rest => decide (got = value) && checkSequence value rest

inductive LegalSequence : Option Bytes → List HistoryStep → Prop where
  | empty : LegalSequence value []
  | write : LegalSequence next rest → LegalSequence value (.write next :: rest)
  | read : LegalSequence value rest → LegalSequence value (.read value :: rest)

theorem sequence_checker_sound (value : Option Bytes) (steps : List HistoryStep)
    (accepted : checkSequence value steps = true) : LegalSequence value steps := by
  induction steps generalizing value with
  | nil => exact .empty
  | cons step rest ih =>
    cases step with
    | write next => exact .write (ih next accepted)
    | read got =>
      simp only [checkSequence, Bool.and_eq_true, decide_eq_true_eq] at accepted
      obtain ⟨same, accepted⟩ := accepted
      subst got
      exact .read (ih value accepted)

def p99Index (samples : Nat) : Nat := samples - samples / 100 - 1

theorem p99_index_in_range (samples : Nat) (nonempty : 0 < samples) :
    p99Index samples < samples := by
  unfold p99Index
  omega

def bootstrapReady (parentSynced markerDurable : Bool) : Bool := parentSynced && markerDurable

theorem bootstrap_requires_publication (parentSynced markerDurable : Bool)
    (ready : bootstrapReady parentSynced markerDurable = true) :
    parentSynced = true ∧ markerDurable = true := by
  simpa [bootstrapReady] using ready

def signalValues (signal : Nat) (trace : List (Nat × Nat)) : List Nat :=
  trace.filterMap fun sample => if sample.1 = signal then some sample.2 else none

def histogramTotal (signal : Nat) (trace : List (Nat × Nat)) : Nat × Nat :=
  let values := signalValues signal trace
  (values.length, values.sum)

def intervalTotal (before after : Nat × Nat) : Option (Nat × Nat) :=
  if before.1 ≤ after.1 ∧ before.2 ≤ after.2 then
    some (after.1 - before.1, after.2 - before.2)
  else none

theorem appended_histogram_delta (signal : Nat) (warmup interval : List (Nat × Nat)) :
    intervalTotal (histogramTotal signal warmup) (histogramTotal signal (warmup ++ interval)) =
      some (histogramTotal signal interval) := by
  have sumAppend (xs ys : List Nat) : (xs ++ ys).sum = xs.sum + ys.sum := by
    induction xs with
    | nil => simp
    | cons x xs ih => simp [ih, Nat.add_assoc]
  simp [intervalTotal, histogramTotal, signalValues, List.filterMap_append, sumAppend]

theorem other_signal_does_not_change_histogram (signal other elapsed : Nat)
    (trace : List (Nat × Nat)) (different : other ≠ signal) :
    histogramTotal signal ((other, elapsed) :: trace) = histogramTotal signal trace := by
  simp [histogramTotal, signalValues, different]

theorem decreasing_snapshot_rejected (before after : Nat × Nat)
    (decrease : after.1 < before.1 ∨ after.2 < before.2) : intervalTotal before after = none := by
  rcases decrease with fewer | smaller
  · simp [intervalTotal, Nat.not_le_of_gt fewer]
  · simp [intervalTotal, Nat.not_le_of_gt smaller]

end Qualification

section Workloads

inductive WorkloadMethod where
  | read | put | delete
  deriving DecidableEq

def readAssignments (attempts workers : Nat) : List (Nat × Nat) :=
  (List.range attempts).map fun i => (i, i % workers)

theorem read_plan_preserves_slots (attempts workers : Nat) :
    (readAssignments attempts workers).map Prod.fst = List.range attempts := by
  simp [readAssignments, Function.comp_def]

def mixedMethods : List WorkloadMethod :=
  [.read, .read, .read, .read, .read, .read, .read, .put, .put, .delete]

def methodCount (method : WorkloadMethod) (methods : List WorkloadMethod) : Nat :=
  (methods.filter fun m => decide (m = method)).length

theorem mixed_permutation_keeps_mix (shuffled : List WorkloadMethod)
    (perm : shuffled.Perm mixedMethods) :
    methodCount .read shuffled = 7 ∧ methodCount .put shuffled = 2 ∧
      methodCount .delete shuffled = 1 := by
  have same (m : WorkloadMethod) : methodCount m shuffled = methodCount m mixedMethods :=
    (perm.filter fun x => decide (x = m)).length_eq
  rw [same, same, same]
  decide

def mixedKey (lane : Fin 4) (offset : Fin 4) : Nat := lane.val + 4 * offset.val

theorem mixed_key_is_seeded_and_owned (lane offset : Fin 4) :
    mixedKey lane offset < 16 ∧ mixedKey lane offset % 4 = lane.val := by
  constructor
  · have l := lane.isLt
    have o := offset.isLt
    unfold mixedKey
    omega
  · simp [mixedKey, Nat.add_mul_mod_self_left, Nat.mod_eq_of_lt lane.isLt]

theorem mixed_lanes_separate_keys (left right a b : Fin 4)
    (same : mixedKey left a = mixedKey right b) : left = right := by
  apply Fin.ext
  have eq : mixedKey left a % 4 = mixedKey right b % 4 := congrArg (· % 4) same
  rwa [(mixed_key_is_seeded_and_owned left a).2, (mixed_key_is_seeded_and_owned right b).2] at eq

def skewBucket (slot draw : Nat) : Nat := if slot % 10 = 0 then 1 + draw % 3 else 0

theorem skew_block_has_nine_hot_slots (draw : Nat) :
    ((List.range 10).filter fun i => decide (skewBucket i draw = 0)).length = 9 := by
  simp [skewBucket, List.range_succ]

theorem checked_churn_sequence (value : Bytes) :
    LegalSequence none [.write (some value), .write none, .read none] := by
  apply sequence_checker_sound
  simp [checkSequence]

inductive WorkloadOutcome where
  | success | failedRead | rejected | unknown
  deriving DecidableEq

def workloadMutationFailure (evidence : Option Failure) : WorkloadOutcome :=
  match clientFailure evidence with
  | .rejected => .rejected
  | .unknown => .unknown

theorem missing_mutation_outcome_is_not_rejected :
    workloadMutationFailure none = .unknown := rfl

def workloadCount (outcome : WorkloadOutcome) (samples : List WorkloadOutcome) : Nat :=
  (samples.filter fun x => decide (x = outcome)).length

theorem workload_report_is_complete (samples : List WorkloadOutcome) (nonempty : 0 < samples.length) :
    workloadCount .success samples + workloadCount .failedRead samples +
        workloadCount .rejected samples + workloadCount .unknown samples = samples.length ∧
      p99Index samples.length < samples.length := by
  refine ⟨?_, p99_index_in_range _ nonempty⟩
  clear nonempty
  induction samples with
  | nil => rfl
  | cons outcome rest ih =>
    cases outcome <;> simp [workloadCount] at ih ⊢ <;> omega

inductive WorkloadObservation where
  | sdkCall (method : WorkloadMethod)
  | localSample (entry : Entry)

def passiveSamples (entries : List Entry) : List WorkloadObservation :=
  entries.map WorkloadObservation.localSample

theorem passive_samples_never_use_sdk (entries : List Entry) (method : WorkloadMethod) :
    WorkloadObservation.sdkCall method ∉ passiveSamples entries := by
  simp [passiveSamples]

theorem tagged_repairs_supply_expected_samples (value old tombstone : Entry)
    (newValue : 0 < value.tag) (present : value.payload.isSome)
    (older : old.tag < tombstone.tag) (absent : tombstone.payload = none) :
    passiveSamples [install initial value, install old tombstone] =
        [.localSample value, .localSample tombstone] ∧
      (install initial value).payload.isSome ∧
      (install old tombstone).payload = none ∧ 0 < (install old tombstone).tag := by
  have positive : 0 < tombstone.tag := by omega
  simp [passiveSamples, install, initial, newValue, older, present, absent, positive]

def checkpointOverlap (callStart callEnd compactStart compactEnd : Nat) : Bool :=
  decide (max callStart compactStart < min callEnd compactEnd)

theorem checkpoint_overlap_has_common_time (callStart callEnd compactStart compactEnd : Nat)
    (observed : checkpointOverlap callStart callEnd compactStart compactEnd = true) :
    ∃ t, callStart ≤ t ∧ t < callEnd ∧ compactStart ≤ t ∧ t < compactEnd := by
  simp only [checkpointOverlap, decide_eq_true_eq] at observed
  exact ⟨max callStart compactStart, Nat.le_max_left _ _,
    Nat.lt_of_lt_of_le observed (Nat.min_le_left _ _), Nat.le_max_right _ _,
    Nat.lt_of_lt_of_le observed (Nat.min_le_right _ _)⟩

end Workloads

section Release

inductive GoModule where
  | pb | sdk | store
  deriving DecidableEq

def moduleDir : GoModule → String
  | .pb => "pb"
  | .sdk => "sdk"
  | .store => "store"

def modulePath (m : GoModule) : String := "github.com/anaregdesign/knot/" ++ moduleDir m

def moduleTag (m : GoModule) (version : String) : String := moduleDir m ++ "/" ++ version

def moduleRank : GoModule → Nat
  | .pb => 0
  | .sdk => 1
  | .store => 2

structure ModuleCommit where
  utc : String
  revisionPrefix : String

def pseudoVersion (commit : ModuleCommit) : String :=
  "v0.0.0-" ++ commit.utc ++ "-" ++ commit.revisionPrefix

structure ModuleRef where
  part : GoModule
  version : String
  deriving DecidableEq

def anchorRef (part : GoModule) (commit : ModuleCommit) : ModuleRef :=
  ⟨part, pseudoVersion commit⟩

def moduleRequirements (pb sdk : ModuleCommit) : GoModule → List ModuleRef
  | .pb => []
  | .sdk => [anchorRef .pb pb]
  | .store => [anchorRef .pb pb, anchorRef .sdk sdk]

theorem module_dependencies_descend (pb sdk : ModuleCommit) (part : GoModule) (dep : ModuleRef)
    (needed : dep ∈ moduleRequirements pb sdk part) : moduleRank dep.part < moduleRank part := by
  cases part
  · simp [moduleRequirements] at needed
  · simp only [moduleRequirements, List.mem_singleton] at needed
    subst dep
    simp [moduleRank, anchorRef]
  · simp only [moduleRequirements, List.mem_cons, List.not_mem_nil, or_false] at needed
    rcases needed with rfl | rfl <;> simp [moduleRank, anchorRef]

def remoteAnchors (pb sdk : ModuleCommit) : List ModuleRef :=
  [anchorRef .pb pb, anchorRef .sdk sdk]

def resolveStandalone (remote : List ModuleRef) (requested : ModuleRef) : Option ModuleRef :=
  if requested ∈ remote then some requested else none

theorem bootstrap_requirements_are_present (pb sdk : ModuleCommit) (part : GoModule)
    (dep : ModuleRef) (needed : dep ∈ moduleRequirements pb sdk part) :
    resolveStandalone (remoteAnchors pb sdk) dep = some dep := by
  have present : dep ∈ remoteAnchors pb sdk := by
    cases part
    · simp [moduleRequirements] at needed
    · simp only [moduleRequirements, List.mem_singleton] at needed
      simp [remoteAnchors, needed]
    · exact needed
  simp [resolveStandalone, present]

def resolvePreview (candidate : ModuleRef) (remote : List ModuleRef) (asked : ModuleRef) :
    Option ModuleRef :=
  if asked = candidate then some candidate else resolveStandalone remote asked

theorem local_preview_is_not_a_remote_module (candidate : ModuleRef) (remote : List ModuleRef)
    (unpublished : candidate ∉ remote) :
    resolvePreview candidate remote candidate = some candidate ∧
      resolveStandalone remote candidate = none := by
  simp [resolvePreview, resolveStandalone, unpublished]

def canonicalDecimal : List Char → Bool
  | [] => false
  | '0' :: rest => rest.isEmpty
  | first :: rest => first.isDigit && rest.all Char.isDigit

def releaseTagParts : List Char → List (List Char)
  | [] => [[]]
  | '.' :: rest => [] :: releaseTagParts rest
  | ch :: rest =>
    match releaseTagParts rest with
    | [] => [[ch]]
    | part :: parts => (ch :: part) :: parts

def releaseTagAllowed (tag : String) : Bool :=
  match releaseTagParts tag.toList with
  | [['v', '0'], minor, patch] =>
    decide (tag.length ≤ 128) && canonicalDecimal minor && canonicalDecimal patch
  | _ => false

theorem checked_release_tag (tag : String) (valid : releaseTagAllowed tag = true) :
    ∃ minor patch, releaseTagParts tag.toList = [['v', '0'], minor, patch] ∧ tag.length ≤ 128 ∧
      canonicalDecimal minor = true ∧ canonicalDecimal patch = true := by
  unfold releaseTagAllowed at valid
  split at valid
  · rename_i minor patch parts
    simp only [Bool.and_eq_true, decide_eq_true_eq] at valid
    exact ⟨minor, patch, parts, valid.1.1, valid.1.2, valid.2⟩
  · contradiction

inductive ReleaseEvent where
  | branch
  | pullRequest
  | createdTag (tag : String)
  | other

structure ReleaseTargets where
  version : String
  image : String

def releaseTargets (tag : String) : ReleaseTargets :=
  ⟨tag, "ghcr.io/anaregdesign/knot-store:" ++ tag⟩

def publicationPlan (upstream leanPassed preflightPassed : Bool) :
    ReleaseEvent → Option ReleaseTargets
  | .createdTag tag =>
    if upstream && leanPassed && preflightPassed && releaseTagAllowed tag then
      some (releaseTargets tag)
    else none
  | _ => none

theorem publication_requires_verified_new_tag (upstream leanPassed preflightPassed : Bool)
    (event : ReleaseEvent) (target : ReleaseTargets)
    (plan : publicationPlan upstream leanPassed preflightPassed event = some target) :
    upstream = true ∧ leanPassed = true ∧ preflightPassed = true ∧
      ∃ tag, event = .createdTag tag ∧ releaseTagAllowed tag = true := by
  cases event <;> simp only [publicationPlan] at plan
  case createdTag tag =>
    split at plan
    · rename_i checks
      simp only [Bool.and_eq_true] at checks
      exact ⟨checks.1.1.1, checks.1.1.2, checks.1.2, tag, rfl, checks.2⟩
    · contradiction
  all_goals contradiction

theorem image_coordinate_agrees (upstream leanPassed preflightPassed : Bool)
    (event : ReleaseEvent) (target : ReleaseTargets)
    (plan : publicationPlan upstream leanPassed preflightPassed event = some target) :
    event = .createdTag target.version ∧ target.image = "ghcr.io/anaregdesign/knot-store:" ++ target.version := by
  obtain ⟨official, lean, preflight, tag, rfl, valid⟩ :=
    publication_requires_verified_new_tag upstream leanPassed preflightPassed event target plan
  have same : releaseTargets tag = target := by
    simpa [publicationPlan, official, lean, preflight, valid] using plan
  subst target
  exact ⟨rfl, rfl⟩

theorem release_tag_parts_prefix (ch : Char) (rest : List Char) (notDot : ch ≠ '.') :
    ∃ first parts, releaseTagParts (ch :: rest) = (ch :: first) :: parts := by
  rw [releaseTagParts.eq_3 ch rest notDot]
  cases releaseTagParts rest <;> simp

theorem module_tag_never_publishes_image (upstream leanPassed preflightPassed : Bool)
    (part : GoModule) (version : String) :
    publicationPlan upstream leanPassed preflightPassed (.createdTag (moduleTag part version)) = none := by
  have first (ch : Char) (rest : List Char) (notDot : ch ≠ '.') (notV : ch ≠ 'v')
      (tag : String) (parts : tag.toList = ch :: rest) : releaseTagAllowed tag = false := by
    cases accepted : releaseTagAllowed tag with
    | false => rfl
    | true =>
      obtain ⟨minor, patch, canonical, _⟩ := checked_release_tag tag accepted
      obtain ⟨tail, more, shape⟩ := release_tag_parts_prefix ch rest notDot
      rw [parts, shape] at canonical
      exact (notV (List.cons.inj (List.cons.inj canonical).1).1).elim
  have rejected : releaseTagAllowed (moduleTag part version) = false := by
    cases part
    · refine first 'p' ('b' :: '/' :: version.toList) (by decide) (by decide) _ ?_
      simp [moduleTag, moduleDir, String.data_append]
    · refine first 's' ('d' :: 'k' :: '/' :: version.toList) (by decide) (by decide) _ ?_
      simp [moduleTag, moduleDir, String.data_append]
    · refine first 's' ('t' :: 'o' :: 'r' :: 'e' :: '/' :: version.toList) (by decide) (by decide) _ ?_
      simp [moduleTag, moduleDir, String.data_append]
  simp [publicationPlan, rejected]

theorem nonrelease_events_never_publish (upstream leanPassed preflightPassed : Bool) :
    publicationPlan upstream leanPassed preflightPassed .branch = none ∧
      publicationPlan upstream leanPassed preflightPassed .pullRequest = none ∧
      publicationPlan upstream leanPassed preflightPassed .other = none :=
  ⟨rfl, rfl, rfl⟩

example : publicationPlan true true true (.createdTag "v0.1.2") =
    some (releaseTargets "v0.1.2") := by
  have valid : releaseTagAllowed "v0.1.2" = true := by decide
  simp [publicationPlan, valid]

example : (["0.1.2", "v1.1.2", "v0.01.2", "v0.1.2-rc.1", "v0.1.2+3"].all
    fun tag => !releaseTagAllowed tag) = true := by
  decide

end Release

end Knot.V0
