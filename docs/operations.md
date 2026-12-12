# Operating fixed-membership Knot v0

## Prepare the cluster

Choose a cluster name, one stable HTTPS peer authority per Store, and a fixed order for that list. All replicas use the same cluster name and ordered list; a replica's zero-based index is its persistent identity. Do not add, replace, or reorder peers in a running v0 cluster. Three Stores tolerate one unreachable member when the other two can communicate and persist updates; a single Store has no replica fault tolerance.

Use a dedicated durable volume for each identity, with an already durable parent directory and a new child path for the database. Qualify the exact [Tarp revision and storage stack](qualification.md) before relying on durable acknowledgment, including directory and file flushes on the intended device and filesystem. Do not run two processes against one identity or database, share database volumes between members, or start from an older snapshot. Keep room for live data, retained tombstones and reservations, and compaction scratch space.

Issue a distinct certificate and private key to each replica from the shared CA trust bundle. Each leaf needs server and client authentication usage, exactly one URI SAN `spiffe://knot/<cluster>/replica/<id>`, and the DNS or IP SAN for its own peer endpoint. Public clients and scrapers need a separate client authentication certificate with exactly one URI SAN `spiffe://knot/<cluster>/client/<name>`. These credentials can access every Keyspace; issue and protect them accordingly. Keep private keys out of source, images, and environment variable values; mount readable credential files instead.

On Kubernetes, use stable, individual pod DNS names for the peer list and retain a separate persistent volume per replica. Give the public SDK the Service's HTTPS DNS endpoint. If Stores terminate mTLS, include that Service DNS name in every serving certificate in addition to the peer SAN. A TCP probe can check that a listener exists; it cannot certify a quorum or a healthy database.

## Start and reopen

Set the environment for each replica. Example for replica 0 (adjust the paths if running the binary outside the image):

```dotenv
KNOT_CLUSTER=example-knot
KNOT_MEMBER_ID=0
KNOT_PEERS=https://knot-0.example.net:8443,https://knot-1.example.net:8443,https://knot-2.example.net:8443
KNOT_DB=/var/lib/knot/db
KNOT_CA=/run/knot/tls/ca.pem
KNOT_CERT=/run/knot/tls/cert.pem
KNOT_KEY=/run/knot/tls/key.pem
KNOT_LISTEN=:8443
```

For the image, give UID/GID `65532` read access to the mounted credentials and write access to the database parent. For example, with the above settings in `knot-0.env` and `KNOT_VERSION` set in the shell to a published version, run:

```sh
docker run --rm --name knot-0 --read-only -p 8443:8443 \
  --env-file knot-0.env \
  --mount type=bind,src=/srv/knot-0,dst=/var/lib/knot \
  --mount type=bind,src=/srv/knot-0-tls,dst=/run/knot/tls,readonly \
  "ghcr.io/anaregdesign/knot-store:$KNOT_VERSION"
```

You can also pin the image by digest. For the very first start of a new cluster, add `--env KNOT_BOOTSTRAP=true` (or set `KNOT_BOOTSTRAP=true` when starting the binary). `KNOT_DB` must not yet exist. Then remove the bootstrap setting for every subsequent start, including orchestrator restarts: mount the same intact volume, keep the same cluster name, member index and peer list, and leave `KNOT_BOOTSTRAP` unset or `false`. If an initial start is interrupted, a successful ordinary reopen recognizes a complete bootstrap; a refusal is not authorization to reinitialize a member. Check every open error before restoring service.

The [authenticated quorum](v0.md#authenticated-quorums) and [maintenance](v0.md#repair-and-maintenance) contracts list the tunables; the [Go configuration](../store/internal/config/config.go) is their implementation reference. After the members are up, check that an SDK read and then a write/read/delete on a disposable key work via the public endpoint. A TLS handshake or metrics scrape alone does not verify cluster operation.

## Failure, recovery, and maintenance

If a minority is unavailable, route reads to a Store that can reach a quorum. Without a quorum, expect errors rather than stale success. Do not resubmit an unknown Put or Delete automatically; reconcile with the application. A successful read can tell you the current state, not whether a particular previous mutation ran.

Restore connectivity and restart an affected Store only with its intact, current database, fixed identity, and valid certificate. Background repair sends original tags, including tombstones, even without client traffic; do not expect a fixed catch-up time. If the database is lost, corrupt, or rolled back, take that identity out of service and escalate; there is no supported replacement or restore under that ID. Do not reset the database to regain a quorum. For a v0 version change, assume neither mixed-version operation nor old-data reopen is supported; plan and verify an application-level migration or a separate new cluster.

Leave explicit checkpoints off unless there is measured spare I/O and CPU capacity. Enable `ordinary` or `key-order` via `KNOT_COMPACT_MODE`, keeping additional room over the free-space heuristic for scratch data and intervening writes. Tarp's automatic work is separate. Do not delete retained metadata to reclaim space. Scrape each replica's `/metrics` over mTLS using an authorized client certificate; use the [qualification guide](qualification.md#workload-measurements) to interpret replica wait, Tarp latency, cache, and maintenance metrics.

## Verify and publish a release

Run preflight from a clean checkout of the intended revision. `scripts/gen-proto.sh` checks and regenerates the schemas with pinned Buf; regenerated bindings must match the checkout. `bash scripts/smoke-packages.sh` archives each module from `HEAD`, then builds the generated packages, SDK, and Store command in independent consumers with `GOWORK=off`. Its temporary local proxy tests packaging without creating a tag or replacing any sibling dependency. To build and boot the native image locally:

```sh
docker build -f store/Dockerfile -t knot-store:smoke .
KNOT_TEST_IMAGE=knot-store:smoke go test ./store -run '^TestReleaseImage$' -count=1
```

From verified revisions, use `pb/v0.MINOR.PATCH`, `sdk/v0.MINOR.PATCH`, and `store/v0.MINOR.PATCH` for the three Go modules. Verify dependency versions are already reachable before tagging a dependent module; use each module's own version, not an implied common version. Once tagged, consumers can use `go get github.com/anaregdesign/knot/sdk@v0.MINOR.PATCH` or `go install github.com/anaregdesign/knot/store/cmd/knot-store@v0.MINOR.PATCH` with the intended SDK or Store version. Generated contracts remain under `github.com/anaregdesign/knot/pb/knot/v1`. During bootstrap, keep the exact source commits of pinned pseudo-versions reachable. Use `GOWORK=off GOPROXY=direct go list -m -json <module>@<version>` to check a remote pin independently of the local proxy.

At the module split, the committed `pb` and `sdk` requirements resolved with the default public Go proxy and checksum database as `v0.0.0-20261212014229-629fb7d28cb9` and `v0.0.0-20261212015014-2b8f130cbcc9`, respectively. The independent consumers compiled the three candidate artifacts using those actual sibling pins, not local replacement modules. Retain the anchor commits when integrating the branch.

Only a new canonical root `v0.MINOR.PATCH` tag can publish the Store image. Its workflow waits for verification and pushes only the matching versioned image, not `latest`. Check both platform manifests and the source revision label. Confirm GHCR visibility and repository access before directing users to the image. Do not move a published Git tag to fix a release; publish a new version.
