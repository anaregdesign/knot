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

def Key.withinBounds (k : Key) : Prop :=
  0 < k.space.length ∧ k.space.length ≤ keyspaceLimit ∧ k.key.length ≤ keyLimit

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

end Knot.V0
