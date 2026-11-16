# Third-party notices

Capital Jaal is licensed under [Apache-2.0](LICENSE). It runs on, builds from, or includes the third-party software below. Each keeps its own licence.

## Software the network runs (unmodified images, pulled at start)

| Software | Used as | Licence | Source |
|---|---|---|---|
| Drunix v1.0.0 (peer, orderer, Validation Service) | The ledger network | Apache-2.0 | https://github.com/npci/drunix |
| YugabyteDB 2025.2.0.0 | Each organisation's SQL state database | Apache-2.0 (database core) | https://github.com/yugabyte/yugabyte-db |
| KeyDB 6.3.4 | Each organisation's transient store | BSD-3-Clause | https://github.com/Snapchat/KeyDB |
| Caddy 2.10 | HTTPS front door (public deployment only) | Apache-2.0 | https://github.com/caddyserver/caddy |

Drunix is derived from Hyperledger Fabric (Apache-2.0).

## Software built into the images this repository publishes

**Tools image** (`network/Dockerfile`): the Drunix v1.0.0 command-line tools (`peer`, `configtxgen`, `cryptogen`, `osnadmin`, `configtxlator`) and its chaincode-as-a-service builder, compiled without changes from the tagged release, at a commit hash the build verifies. The image carries Drunix's licence text at `/opt/network-template/DRUNIX-LICENSE`. The upstream peer configuration is copied with two edits, both listed in the Dockerfile.

**Chaincode and app images**: built from the Go modules below, vendored in `chaincode/vendor` and `app/vendor`. Each module's licence file is kept beside its code there.

| Go module | Version | Licence | In |
|---|---|---|---|
| github.com/hyperledger/fabric-chaincode-go/v2 | v2.0.0 | Apache-2.0 | chaincode |
| github.com/hyperledger/fabric-gateway | v1.10.1 | Apache-2.0 | app |
| github.com/hyperledger/fabric-protos-go-apiv2 | v0.3.7 | Apache-2.0 | chaincode, app |
| github.com/jackc/pgx/v5 | v5.7.6 | MIT | app |
| github.com/jackc/pgpassfile | v1.0.0 | MIT | app |
| github.com/jackc/pgservicefile | v0.0.0-20240606120523-5a60cdf6a761 | MIT | app |
| github.com/jackc/puddle/v2 | v2.2.2 | MIT | app |
| github.com/miekg/pkcs11 | v1.1.2 | BSD-3-Clause | app |
| golang.org/x/crypto | v0.44.0 | BSD-3-Clause | app |
| golang.org/x/net | v0.34.0, v0.47.0 | BSD-3-Clause | chaincode, app |
| golang.org/x/sync | v0.19.0 | BSD-3-Clause | app |
| golang.org/x/sys | v0.29.0, v0.38.0 | BSD-3-Clause | chaincode, app |
| golang.org/x/text | v0.21.0, v0.31.0 | BSD-3-Clause | chaincode, app |
| google.golang.org/genproto/googleapis/rpc | v0.0.0-20250115164207-1a7da9e5054f, v0.0.0-20251029180050-ab9386a59fda | Apache-2.0 | chaincode, app |
| google.golang.org/grpc | v1.67.3, v1.78.0 | Apache-2.0 | chaincode, app |
| google.golang.org/protobuf | v1.36.3, v1.36.11 | BSD-3-Clause | chaincode, app |

The Go toolchain and standard library (BSD-3-Clause) compile every binary. The images are based on Debian (`debian:bookworm-slim`), whose packages carry their own licences under `/usr/share/doc/*/copyright`.

The UI uses no third-party code: it is plain HTML, CSS and JavaScript written for this project.

## Names

Product and project names above belong to their owners. They are used here only to identify the software. Capital Jaal is not affiliated with, or endorsed by, any of them.
