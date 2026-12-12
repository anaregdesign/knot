# Knot Protobuf contracts

Handwritten schemas live under `pb/proto/knot/`. The [Buf v2 workspace](https://buf.build/docs/configuration/v2/buf-yaml/) is `pb/`, with one module rooted at `proto`. Buf resolves names and imports relative to the module root, not the workspace or repository. The source bytes and the canonical import `"knot/v1/store.proto"` do not change when the physical root moves from `pb/` to `pb/proto/`.

| Contract | Schema | Canonical descriptor name | Generated Go packages (relative to the repository root) |
| --- | --- | --- | --- |
| Public StoreService | [store.proto](proto/knot/v1/store.proto) | `knot/v1/store.proto` | `pb/knot/v1`, `pb/knot/v1/knotv1connect` |
| Internal PeerService | [peer.proto](proto/knot/peer/v1/peer.proto) | `knot/peer/v1/peer.proto` | `pb/knot/peer/v1`, `pb/knot/peer/v1/peerv1connect` |

Both plugins use source-relative output. In the [Buf generation template](https://buf.build/docs/configuration/v2/buf-gen-yaml/), the output directory `.` is `pb/` when invoked from that workspace. The layout follows [Hitch's source/output separation](https://github.com/anaregdesign/hitch/blob/7bf21ec2bd6e39341b066dca9692b00fac76a6cf/pb/README.md) without adopting Hitch's services. The standalone Go module is `github.com/anaregdesign/knot/pb`, tagged `pb/v0.MINOR.PATCH`. Package import paths are unchanged. Its `contract` and `transport` packages share wire limits and TLS/endpoint primitives with the SDK and Store without importing either module. See the [v0 RPC and release contracts](../docs/v0.md) for behavior and versioning.

## Verify and regenerate

From the repository root, with Buf `1.72.0` and the Go workspace toolchain available:

```sh
scripts/gen-proto.sh
git status --short -- pb/
go test ./store ./store/internal/rpc
```

The script installs the pinned Go and ConnectRPC plugins into a temporary directory, then formats (check only), lints, builds and generates from `pb/`. An unsupported Buf version or a failed command stops the script. Release preflight uses the same script and rejects any regenerated file that differs from the checked-in output. Do not hand-edit generated files or use `buf breaking` as a v0 release gate.

For this layout migration, compare the complete descriptor sets with the same Buf executable and options. With `before` pointing to a checkout of `795c34646f18e09f3311ab1b7d5aaad5ddf9814b` and `after` to the migrated checkout:

```sh
out=$(mktemp -d)
(cd "$before" && buf build --as-file-descriptor-set -o "$out/before.binpb")
(cd "$after/pb" && buf build --as-file-descriptor-set -o "$out/after.binpb")
cmp "$out/before.binpb" "$out/after.binpb"
```

Do not suppress imports or source info for this comparison. An exact match checks the file names, package and type descriptors, service methods, options, dependencies, field numbers and source locations together. Also regenerate and compare bindings; an abstract path proof does not check an installed compiler or plugin.

The complete descriptor sets matched byte for byte with Buf `1.72.0` (SHA-256 `b294a48a1d28e044e8b4d9c491d25f4bc4c9ed55b649b7f80926a10707acb9fe`). Two regenerations also matched the existing Go and ConnectRPC bindings.
