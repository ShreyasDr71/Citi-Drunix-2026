# Capital Jaal chaincode, run as an external chaincode service (CCAAS).
# Dependencies are vendored (chaincode/vendor), so the build needs no downloads.
# Tests run inside the build: a failing test means no image.
FROM golang:1.26.8@sha256:0f063af2d465d8dcae54cce04278ada488b96f77b42449c8d071e47d016cc65a AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY . .
RUN go test -mod=vendor ./... && go build -mod=vendor -trimpath -ldflags="-s -w" -o /out/jaal-cc .
# Licence texts of the vendored modules travel with the binary.
RUN mkdir -p /out/licenses && find vendor -type f \( -iname 'LICENSE*' -o -iname 'NOTICE*' -o -iname 'COPYING*' \) -exec cp --parents {} /out/licenses/ \;

FROM debian:bookworm-slim
RUN useradd -u 10001 -M -s /usr/sbin/nologin cc
COPY --from=build /out/jaal-cc /usr/local/bin/jaal-cc
COPY --from=build /out/licenses /licenses
USER 10001
EXPOSE 9999
# network-setup computes the package ID and shares it on the /network volume.
ENTRYPOINT ["/bin/sh", "-c", "until [ -s /network/cc/package_id ]; do echo waiting for chaincode package id; sleep 2; done; export CHAINCODE_ID=$(cat /network/cc/package_id); exec jaal-cc"]
