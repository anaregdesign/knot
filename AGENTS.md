# Knot agent instructions

## Before implementing

1. Follow the [development guide](docs/development.md#per-slice-implementation-gate). Before **each implementation slice**, update the [specification](docs/specification.md) and every affected document with the decisions, boundaries, errors, assumptions, and construction from the selected dependencies' public contracts.
2. Formalize that construction in [`formal/`](formal/) and update the corresponding Lean definitions, assumptions, theorems, and proofs. Derive the premises of any reused theorem for this slice. Run the [pinned Lean check](docs/design.md#safety-argument-and-checked-model) with warnings as errors and verify that [CI](.github/workflows/lean.yml) checks the new proofs.
3. Record what is proved, under which assumptions, and what remains unverified. Commit the specifications and verified proofs before implementing the slice. If the proof fails, the documents disagree, or a decision changes, return to the gate. Neither a prior green model nor a proof under external assumptions certifies Go, TLS, storage, or performance.

## Repository conventions

- Follow the [Go code organization guide](docs/development.md#go-code-organization): use Clean Architecture to keep dependencies pointing inward, split code into cohesive Go subpackages, and name files so related types and methods are easy to find.
- Treat `.proto` files under `pb/proto/` as the source of truth for the RPC interface and domain model. Follow the [Protobuf layout guide](pb/README.md) for Buf and Go/ConnectRPC generation; never edit generated code by hand.
- In `v0.x.x`, do not keep compatibility-only code. Assign field numbers from 1 using the lowest legal numbers, without leaving gaps for compatibility. Do not require `buf breaking` to pass.
- Use the [Knot glossary](docs/glossary.md) for shared terminology with Hitch. Keep Tarp's local persistence, caching, and physical compaction separate from Knot's Keyspaces, replicated ordering, tombstone retention, and maintenance scheduling. Check for duplicates and report confirmed general-purpose engine gaps in English on [Tarp GitHub Issues](https://github.com/anaregdesign/tarp/issues), with evidence and the required storage contract.
- Prefer the standard library and justify any additional dependency against its alternatives. Use English for repository artifacts, issues, pull requests, and commits, and follow the [repository's Git and GitHub conventions](docs/specification.md#development-and-releases).
