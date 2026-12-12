# Development process

The formalization policy covers technical specifications, behavior, constraints, and guarantees in all repository documentation, including the specification, design documents, glossary, and operations documentation.

## Per-slice implementation gate

1. **Document each slice.** Update the [specification](specification.md) and every affected document before implementation. Record behavior, boundaries, errors, assumptions, trade-offs, and how the selected public dependency contracts construct the behavior.
2. **Construct and verify the model.** Update the relevant definitions, assumptions, and proofs in [`formal/`](../formal/). If reusing a theorem, show how the slice's construction supplies its premises; do not assume the desired conclusion. Run the [pinned Lean verification](design.md#safety-argument-and-checked-model) with warnings as errors and confirm the new proof is covered by green Lean CI.
3. **Commit the gate before code.** Record the theorem names, verification result, and unverified boundaries, and commit the documentation and proofs before touching the slice's product code. If verification fails, documents or models conflict, or a decision changes, revise and re-verify before proceeding. Passing only the old model is not sufficient.
4. **Implement against the verified contract.** Change `.proto` definitions under `pb/proto/` before changing their Go consumers. Follow the [Protobuf layout and verification guide](../pb/README.md) to regenerate Go/ConnectRPC code with Buf instead of editing it, then validate the implementation and contract tests.

This gate applies to future implementation; it does not mean that existing documentation is already proved. The design documents state the current model's limits. Test the Go implementation and measure its behavior separately: a Lean proof does not verify the implementation or establish empirical results.

## Go workspace

The root `go.work` selects the `pb`, `sdk`, and `store` checkouts for local builds. From the root, use `go test -race ./pb/... ./sdk/... ./store/...` and `go vet ./pb/... ./sdk/... ./store/...`; `./...` does not select all modules from a workspace root. The workspace must not replace released module requirements. Verify independent resolution without the workspace using the [release preflight](operations.md#verify-and-publish-a-release).

## Go code organization

Use Clean Architecture to keep Go code maintainable. Dependencies point inward: Knot's core data types, ordering rules, and replication policy do not depend on concrete ConnectRPC, Tarp, or Prometheus adapters. Split code into cohesive subpackages where responsibilities and dependency boundaries are clear. Follow Go conventions, using `internal/` where appropriate, without prescribing a layer count, package names, or interfaces.

Use consistent file names so types and their methods are easy to find. For example, put `Replica` and its closely related methods in `replica.go`. If they need to be split, keep the prefix in files such as `replica_read.go` and `replica_write.go`. Do not create a separate file for every type or method.
