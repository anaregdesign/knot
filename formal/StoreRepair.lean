import StoreRefinement

namespace Knot.Store

open V0 (Key Bytes)

def byteLess (a b : UInt8) : Prop := a.toNat < b.toNat

instance : DecidableRel byteLess :=
  fun a b => inferInstanceAs (Decidable (a.toNat < b.toNat))

/-- Tarp's inclusive lower bound can express strict advancement, even if a
    later record key extends the last key with a zero byte. -/
theorem scan_cursor_strict (last key : Bytes) :
    List.Lex byteLess last key ↔ last ++ [0] = key ∨ List.Lex byteLess (last ++ [0]) key := by
  induction last generalizing key with
  | nil =>
    cases key with
    | nil => simp
    | cons b tail =>
      simp only [List.nil_append, List.nil_lex_cons', true_iff, List.cons.injEq, List.cons_lex_cons_iff]
      by_cases zero : b = 0
      · subst b
        cases tail <;> simp
      · have positive : 0 < b.toNat := by
          by_cases pos : 0 < b.toNat
          · exact pos
          · exact False.elim (zero (UInt8.toNat_inj.mp (by simpa using Nat.eq_zero_of_not_pos pos)))
        exact Or.inr (Or.inl (by simpa [byteLess] using positive))
  | cons a last ih =>
    cases key with
    | nil => simp
    | cons b key =>
      simp only [List.cons_append, List.cons_lex_cons_iff, List.cons.injEq]
      rw [ih key]
      constructor
      · rintro (less | ⟨eq, same | greater⟩)
        · exact Or.inr (Or.inl less)
        · exact Or.inl ⟨eq, same⟩
        · exact Or.inr (Or.inr ⟨eq, greater⟩)
      · rintro (⟨eq, same⟩ | less | ⟨eq, greater⟩)
        · exact Or.inr ⟨eq, Or.inl same⟩
        · exact Or.inl less
        · exact Or.inr ⟨eq, Or.inr greater⟩

theorem sweep_reset_revisits_behind_cursor (last key : Bytes)
   (behind : ¬ List.Lex byteLess last key) (entries : List Bytes)
   (inserted : key ∈ entries) :
   key ∉ entries.filter (fun k => decide (last ++ [0] = k ∨
     List.Lex byteLess (last ++ [0]) k)) ∧ key ∈ entries := by
 refine ⟨?_, inserted⟩
 intro selected
 exact behind ((scan_cursor_strict last key).mpr (of_decide_eq_true (List.mem_filter.mp selected).2))

theorem older_repair_retains_record_and_ceiling {h : History n} {k : Key} {s rpc t : Nat}
   {source peer auth : Fin n} {e : Entry}
   (delivered : h t = .repair k s rpc source peer auth e .confirmed)
   (older : e.tag < (record h peer k t).tag) :
   record h peer k (t + 1) = record h peer k t ∧
     (window h peer k (t + 1)).ceiling = (window h peer k t).ceiling := by
 refine ⟨?_, repair_does_not_change_ceilings delivered peer k⟩
 simp [record, incoming, delivered, Action.delivery, Finish.published,
   settled_record_refines_install, install_older (Nat.le_of_lt older)]

theorem restart_fences_old_capture {cfg : Config} {h : History n} (run : Reachable cfg h)
   {k : Key} {captured crash sent : Nat} {source target : Fin n} {e : Entry}
   (before : captured ≤ crash) (after : crash < sent) (stopped : h crash = .crash source)
   (offered : h sent = .offer k captured source target e) : False := by
 have step := run sent
 simp only [Step, offered] at step
 exact step.2.2.2 ⟨crash, after⟩ before stopped

/-- Delivery-side scheduling premise, not a Knot safety guard: each stable
    page is repeatedly usable for each eligible destination. False for a
    scheduler/breaker combination that can starve a key or destination. -/
def RepeatedPages (h : History n) (source : Fin n) (keys : List Key) (size : Nat) : Prop :=
  ∀ page target, target ≠ source → ∀ after,
    ∀ k ∈ V0.scanPage size page keys,
      ∃ s rpc e, after ≤ s ∧ h rpc = .offer k s source target e

def RepeatedOffers (h : History n) (k : Key) (source target : Fin n) : Prop :=
  ∀ after, ∃ s rpc e, after ≤ s ∧ h rpc = .offer k s source target e

theorem stable_key_gets_offers {h : History n} {source target : Fin n} {keys : List Key}
    {size : Nat} (positive : 0 < size) (pages : RepeatedPages h source keys size)
    (other : target ≠ source) (i : Fin keys.length) :
    RepeatedOffers h keys[i.val] source target := by
  obtain ⟨page, member⟩ := V0.bounded_scan_covers_index keys size positive i
  intro after
  exact pages page target other after _ member

def FairDelivery (h : History n) (k : Key) (cut : Nat) (source : Fin n)
    (healthy : Fin n → Bool) : Prop :=
  ∀ target, healthy target = true → target ≠ source → RepeatedOffers h k source target →
    ∃ s rpc applied e, cut ≤ s ∧ h applied = .repair k s rpc source target source e .confirmed

/-- No progress assumption is used by `multiplexed_linearizes`. Here the
    stable key set, surviving frontier, repeated eligible offers and actual
    delivery/storage progress are explicit and independent of the value. -/
theorem bounded_sweeps_converge {cfg : Config} {h : History n} (run : Reachable cfg h)
    (membership : n ≤ 31) (source : Fin n) (cut : Nat) (healthy : Fin n → Bool)
    (keys : List Key) (size : Nat) (positive : 0 < size) (pages : RepeatedPages h source keys size)
    (i : Fin keys.length) (latest : Entry)
    (survives : record h source keys[i.val] cut = latest)
    (atCut : ∀ peer, (record h peer keys[i.val] cut).tag ≤ latest.tag)
    (quiet : ∀ t peer e, cut ≤ t → incoming h peer keys[i.val] t = some e → e.tag ≤ latest.tag)
    (fair : FairDelivery h keys[i.val] cut source healthy) :
    ∃ t, ∀ peer, healthy peer = true → ∀ later ≥ t, record h peer keys[i.val] later = latest := by
  let k := keys[i.val]
  have accepted := projection_accepted run membership k
  have quiet' t peer e past (received : Protocol.delivery (project h k) t peer = some e) :=
    quiet t peer e past ((delivery_refines h k t peer).symm.trans received)
  have result := Protocol.repair_converges_from_capture accepted latest
    ((durable_refines h k source cut).trans survives)
    (fun peer => (durable_refines h k peer cut).symm ▸ atCut peer) quiet' (by
      intro target up distinct
      obtain ⟨s, rpc, arrived, e, past, received⟩ :=
        fair target up distinct (stable_key_gets_offers positive pages distinct i)
      have delivery := run arrived
      simp only [Step, received] at delivery
      have offer := run rpc
      simp only [Step, delivery.2.1.2] at offer
      have capture := run s
      simp only [Step, offer.1.2] at capture
      refine ⟨s, arrived, e, past, Nat.lt_trans offer.1.1 delivery.2.1.1,
        (durable_refines h k source s).trans capture.2.1, ?_⟩
      simp [project, Action.project, received, k, Finish.published])
  simpa only [durable_refines] using result

/-- A key with no positive tag, and no positive delivery across the cut, needs
    no emitted tag-zero repair. -/
theorem initial_absence_needs_no_repair {cfg : Config} {h : History n} (run : Reachable cfg h)
    (size : n ≤ 31) (k : Key) (cut : Nat)
    (atCut : ∀ i, record h i k cut = initial)
    (quiet : ∀ t i e, cut ≤ t → incoming h i k t = some e → e.tag = 0) :
    ∀ t, cut ≤ t → ∀ i, record h i k t = initial := by
  intro t past
  induction past with
  | refl => exact atCut
  | @step t past ih =>
    intro i
    cases receive : incoming h i k t with
    | none => simpa [record, receive] using ih i
    | some e =>
      have zero := quiet t i e past receive
      have accepted := projection_accepted run size k
      have received := (Protocol.provenance accepted t).2 i e ((delivery_refines h k t i).trans receive)
      have same := Protocol.same_origin_tag accepted received (Or.inl rfl : Protocol.Origin (project h k) t initial) zero
      simp [record, receive, ih i, same, settled_record_refines_install, install_older]

end Knot.Store
