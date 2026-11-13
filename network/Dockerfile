# Drunix tools image for Capital Jaal.
#
# Drunix itself is NOT modified. The Drunix project publishes peer, orderer and
# Validation Service images (npcioss/drunix-*:1.0.0) but no tools image, and the
# stock peer image does not ship the chaincode-as-a-service builder. This file
# compiles those unmodified upstream programs from the pinned v1.0.0 release:
# the peer, configtxgen, cryptogen, osnadmin and configtxlator CLIs, the ccaas
# external builder, the upstream peer configuration, and our bootstrap script.
#
# Build context: repository root.

ARG GO_IMAGE=golang:1.26.8@sha256:0f063af2d465d8dcae54cce04278ada488b96f77b42449c8d071e47d016cc65a

FROM ${GO_IMAGE} AS src
# Default: tag v1.0.0 from GitHub, verified against its exact commit hash, with
# retries over HTTP/1.1 (large HTTP/2 clones fail on unstable links).
# Alternative: DRUNIX_SRC_URL + DRUNIX_SRC_SHA256 point at a tarball of the same
# release (for example a local mirror), verified by SHA-256.
ARG DRUNIX_COMMIT=3fb2b135a5b2adf7e1071d9b1624052a1bbb1772
ARG DRUNIX_SRC_URL=
ARG DRUNIX_SRC_SHA256=
RUN set -e; \
    if [ -n "$DRUNIX_SRC_URL" ]; then \
      curl -fsSL --retry 10 --retry-all-errors --retry-delay 3 -o /tmp/drunix.tgz "$DRUNIX_SRC_URL"; \
      echo "$DRUNIX_SRC_SHA256  /tmp/drunix.tgz" | sha256sum -c -; \
      mkdir /drunix && tar -xzf /tmp/drunix.tgz -C /drunix --strip-components=1 && rm /tmp/drunix.tgz; \
    else \
      git config --global http.version HTTP/1.1; \
      for i in 1 2 3 4 5; do git clone -q --depth 1 --branch v1.0.0 https://github.com/npci/drunix.git /drunix && break; rm -rf /drunix; sleep 10; done; \
      test "$(git -C /drunix rev-parse HEAD)" = "$DRUNIX_COMMIT"; \
    fi
WORKDIR /drunix

FROM src AS build
RUN --mount=type=cache,target=/root/.cache/go-build \
    for c in peer configtxgen cryptogen osnadmin configtxlator; do \
      CGO_ENABLED=0 go build -mod=vendor -buildvcs=false -trimpath -o /out/bin/$c ./cmd/$c || exit 1; done
RUN --mount=type=cache,target=/root/.cache/go-build --mount=type=cache,target=/go/pkg/mod \
    cd ccaas_builder && for c in detect build release; do \
      CGO_ENABLED=0 go build -buildvcs=false -trimpath -o /out/ccaas_builder/bin/$c ./cmd/$c || exit 1; done
# Upstream peer configuration with two changes: the ccaas builder lives on the
# shared /network volume instead of /opt/hyperledger (absent from the stock
# image), and the Docker VM endpoint is disabled because chaincode runs as a
# service (no Docker socket is mounted into any container).
RUN mkdir -p /out/template/peercfg \
 && sed -e 's#path: /opt/hyperledger/ccaas_builder#path: /network/ccaas_builder#' \
        -e 's#endpoint: unix:///var/run/docker.sock#endpoint: ""#' \
      drunix-network/test-network/compose/docker/peercfg/core.yaml > /out/template/peercfg/core.yaml \
 && grep -q 'path: /network/ccaas_builder' /out/template/peercfg/core.yaml \
 && ! grep -q '^ *endpoint: unix:///var/run/docker.sock' /out/template/peercfg/core.yaml \
 && cp -r drunix-network/config /out/template/config \
 && cp LICENSE /out/template/DRUNIX-LICENSE

FROM debian:bookworm-slim AS tools
RUN apt-get update && apt-get install -y --no-install-recommends jq ca-certificates bash tar gzip netcat-openbsd \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/bin/ /usr/local/bin/
COPY --from=build /out/ccaas_builder /opt/network-template/ccaas_builder
COPY --from=build /out/template/ /opt/network-template/
COPY network/crypto-config.yaml /opt/network-template/crypto-config.yaml
COPY network/configtx/ /opt/network-template/configtx/
COPY network/collections_config.json /opt/network-template/collections_config.json
COPY network/setup.sh /usr/local/bin/setup.sh
ENTRYPOINT ["bash", "/usr/local/bin/setup.sh"]
