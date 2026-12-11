# Knot glossary

Use these terms in Knot's API, code, and documentation. Capitalize Keyspace, Store, and SDK in prose. Shared terms follow the [Hitch glossary](https://github.com/anaregdesign/hitch/blob/main/docs/glossary.md) where applicable; Knot does not adopt Hitch's sharding, Raft roles, Keyspace encoding, or transaction protocol.

| Term | Meaning in Knot |
| --- | --- |
| Keyspace | The logical namespace selected by a caller-provided string. |
| Logical key | The caller's opaque key bytes within a Keyspace. |
| Physical key | The local storage key that encodes a Keyspace and logical key without collisions. Its encoding is not part of the external contract. |
| Store | The Knot process that hosts a local replica, serves RPCs, and persists state in Tarp. |
| Replica | A uniquely identified cluster member that holds every Keyspace and key. Replicas can temporarily be at different points in an update's propagation. |
| Peer | Another configured Store addressed by Store-to-Store RPC. |
| SDK | The Go client that connects to one or more configured endpoints. It does not choose a durable order for mutations. |
| Coordinator | The replica that drives one operation's query and, if required, its propagation. This is a per-operation role, not a leader. |
| Entry | A local durable record containing an order tag and either value bytes or a tombstone. |
| Order tag | A comparable identifier allocated once for a mutation of one key. It is not a wall-clock timestamp. |
| Tombstone | An ordered deletion marker. It denotes absence while retaining the tag needed to reject older updates. |
| Replica query | Observations of current local durable state from distinct configured members for one operation. |
| Quorum | A strict majority of the same configured replica membership in the initial design. |
| Durable acknowledgment | Evidence that a replica has durably reached the requested order tag or a greater one, not merely that it received a message. |
| Write-back | Propagation of the read's selected entry with its original tag until a quorum confirms it or has superseded it. It is not a new mutation. |
| Unknown outcome | A mutation whose effect the caller cannot determine from its response or lack of response. It may have taken effect. |
| Key-ordered compaction | Physical compaction that writes retained records in encoded-key order. It does not assign Knot order tags. |

See the [specification](specification.md) for guarantees and the [design decisions](design.md) for the protocol and proof.
