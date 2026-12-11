# Development process

1. **Record each decision.** As soon as a new behavior or constraint is agreed during development, update the [specification](specification.md) or the relevant design document. For an open design question, record the assumptions, trade-offs, and what remains undecided.
2. **Update and verify the model.** Update the corresponding Lean model, assumptions, and theorems in [`formal/`](../formal/), then run the [pinned Lean verification](design.md#safety-argument-and-checked-model). Record what the proofs establish, what they assume, and what remains unverified, including behavior outside the model.
3. **Align the contract and implementation.** Once the specification and model agree, change `pb/*.proto` first if the contract changed, then regenerate Go and ConnectRPC code instead of editing it by hand. Bring the Go implementation and contract tests into line with the resulting contract. Run the tests: a model proof does not verify the Go implementation.
