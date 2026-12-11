# Knot agent instructions

## Before implementing

1. Follow the [development guide](docs/development.md). For each implementation request, update the [specification](docs/specification.md) and affected documents first. The formalization policy covers technical specifications, behavior, constraints, and guarantees in all repository documentation, including the design, glossary, and operations documents.
2. Formalize the target requirements in [`formal/`](formal/) and update the corresponding Lean definitions, assumptions, theorems, and proofs. The [Lean verification](docs/design.md#safety-argument-and-checked-model) must pass before implementation; [CI](.github/workflows/lean.yml) runs the same check on pushes and pull requests. If the documents and model disagree or the relevant proof is unresolved, do not implement.
3. Record design assumptions, trade-offs, what is proved, and what remains unverified. The gate applies to future implementation; it does not certify existing documentation or Go code. Keep formal proofs separate from implementation tests and empirical measurements.

## Repository conventions

- Follow the [Go code organization guide](docs/development.md#go-code-organization): use Clean Architecture to keep dependencies pointing inward, split code into cohesive Go subpackages, and name files so related types and methods are easy to find.
- Treat `.proto` files under `pb/` as the source of truth for the RPC interface and domain model. Use Buf for Protobuf development and Go/ConnectRPC generation; never edit generated code by hand.
- In `v0.x.x`, do not keep compatibility-only code. Assign field numbers from 1 using the lowest legal numbers, without leaving gaps for compatibility. Do not require `buf breaking` to pass.
- Use the [Knot glossary](docs/glossary.md) for shared terminology with Hitch. Keep Tarp's local persistence, caching, and physical compaction separate from Knot's Keyspaces, replicated ordering, tombstone retention, and maintenance scheduling. Check for duplicates and report confirmed general-purpose engine gaps in English on [Tarp GitHub Issues](https://github.com/anaregdesign/tarp/issues), with evidence and the required storage contract.
- Prefer the standard library and justify any additional dependency against its alternatives. Use English for repository artifacts, issues, pull requests, and commits, and follow the [repository's Git and GitHub conventions](docs/specification.md#development-and-releases).
