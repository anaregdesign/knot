# Development process

The formalization policy covers technical specifications, behavior, constraints, and guarantees in all repository documentation, including the specification, design documents, glossary, and operations documentation.

1. **Record each decision.** For every implementation request, update the [specification](specification.md) and affected documents first. Keep them current as new decisions are made. Record design assumptions, trade-offs, and what remains undecided.
2. **Formalize and verify before implementing.** Model the affected requirements in [`formal/`](../formal/) and update the corresponding definitions, assumptions, theorems, and proofs. Run the [pinned Lean verification](design.md#safety-argument-and-checked-model). GitHub Actions runs the same check on pushes and pull requests. Do not start implementation if the documents and model disagree or the relevant proof is unresolved. Record what is proved, under which assumptions, and what remains unverified.
3. **Align the contract and implementation.** After the documents and verified model agree, change `pb/*.proto` first if the contract changed, then regenerate Go and ConnectRPC code with Buf instead of editing it by hand. Bring the Go implementation and contract tests into line with the resulting contract.

This gate applies to future implementation; it does not mean that existing documentation is already proved. The design documents state the current model's limits. Test the Go implementation and measure its behavior separately: a Lean proof does not verify the implementation or establish empirical results.
