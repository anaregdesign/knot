import StoreExamples

#print axioms Knot.V0.read_admission_roundtrip
#print axioms Knot.V0.padded_message_boundary
#print axioms Knot.V0.distinct_keyspaces_do_not_alias
#print axioms Knot.V0.record_budget_boundary
#print axioms Knot.V0.counted_slots_are_distinct
#print axioms Knot.V0.wire_rejection_requires_single_detail
#print axioms Knot.Store.matched_query_uses_original_stream
#print axioms Knot.Store.wrong_phase_cannot_bind

#check Knot.Store.projection_accepted
#check Knot.Store.observed_success_iff_response
#check Knot.Store.multiplexed_linearizes
#check Knot.Store.bounded_sweeps_converge
#check Knot.Store.Examples.multiplexed_reachable
#check Knot.Store.Examples.visible_results
#check Knot.Store.Examples.bad_evidence_rejected
#check Knot.Store.Examples.rejection_and_uncertain_reservation
#check Knot.Store.Examples.mixed_read_requires_writeback
#check Knot.Store.Examples.timeout_before_first_query_can_leave_observable_write
#check Knot.Store.Examples.uncertain_old_frontier_is_also_reachable
#check Knot.Store.Examples.earlier_page_survives_quarantine_not_restart

#print axioms Knot.Store.durable_refines
#print axioms Knot.Store.delivery_does_not_change_other_keys
#print axioms Knot.Store.projection_accepted
#print axioms Knot.Store.multiplexed_linearizes
#print axioms Knot.Store.observed_success_iff_response
#print axioms Knot.Store.abandonment_cannot_be_followed_by_observed_success
#print axioms Knot.Store.observed_rejection_never_dispatched
#print axioms Knot.Store.observed_rejection_cannot_apply
#print axioms Knot.Store.abandoned_selection_has_no_response
#print axioms Knot.Store.uncertain_cannot_supply_ack
#print axioms Knot.Store.matched_ack_durable
#print axioms Knot.Store.put_ack_uses_return_not_frontier
#print axioms Knot.Store.failed_apply_selects_quarantined_frontier
#print axioms Knot.Store.failed_refill_never_issues
#print axioms Knot.Store.recognized_reopen_preserves_frontier
#print axioms Knot.Store.repair_does_not_change_ceilings
#print axioms Knot.Store.older_repair_retains_record_and_ceiling
#print axioms Knot.Store.restart_fences_old_capture
#print axioms Knot.Store.same_key_same_tag
#print axioms Knot.Store.scan_cursor_strict
#print axioms Knot.Store.sweep_reset_revisits_behind_cursor
#print axioms Knot.V0.checkpoint_preserves_committed_suffix
#print axioms Knot.V0.checkpoint_suffix_keeps_later_assignment
#print axioms Knot.Store.stable_key_gets_offers
#print axioms Knot.Store.bounded_sweeps_converge
#print axioms Knot.Store.initial_absence_needs_no_repair
#print axioms Knot.Store.Examples.multiplexed_reachable
#print axioms Knot.Store.Examples.bad_evidence_rejected
