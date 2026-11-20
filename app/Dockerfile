# Capital Jaal API and UI. Build context: the repository root (the app
# imports the chaincode's model and codes). Dependencies are vendored, so the
# build needs no downloads. Tests run inside the build: a failing test means
# no image.
FROM golang:1.26.8@sha256:0f063af2d465d8dcae54cce04278ada488b96f77b42449c8d071e47d016cc65a AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY chaincode ./chaincode
COPY app ./app
WORKDIR /src/app
RUN go test -mod=vendor ./... && go build -mod=vendor -trimpath -ldflags="-s -w" -o /out/jaal-app .
# Licence texts of the vendored modules travel with the binary.
RUN mkdir -p /out/licenses && find vendor -type f \( -iname 'LICENSE*' -o -iname 'NOTICE*' -o -iname 'COPYING*' \) -exec cp --parents {} /out/licenses/ \;

FROM debian:bookworm-slim
RUN useradd -u 10001 -M -s /usr/sbin/nologin app && mkdir -p /data && chown 10001:10001 /data
COPY --from=build /out/jaal-app /usr/local/bin/jaal-app
# Root certificates, for the one outbound HTTPS call (OpenRouter, only
# when AI explanations are switched on).
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/licenses /licenses
USER 10001
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["jaal-app"]
