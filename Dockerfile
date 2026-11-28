# syntax=docker/dockerfile:1
# ATUM research appliance: Go engine + built React dashboard.
# Base images are pinned by multi-arch index digest.

FROM oven/bun:1.3.14@sha256:e10577f0db68676a7024391c6e5cb4b879ebd17188ab750cf10024a6d700e5c4 AS web
WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run build

FROM golang:1.25.14-bookworm@sha256:3b4a11519ad929d1e1d261a12cff056f0c85b735253d7d861346b9c6f8b36437 AS go
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd/ cmd/
COPY internal/ internal/
COPY sdk/go/ sdk/go/
ARG TARGETOS TARGETARCH
RUN GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -ldflags="-s -w" -o /out/atum ./cmd/atum
# Writable state directory owned by the distroless nonroot user (65532).
RUN mkdir -p /out/state && chown 65532:65532 /out/state

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=go /out/atum /usr/local/bin/atum
COPY --from=web /src/web/dist /usr/share/atum/web
COPY config/docker.yaml /etc/atum/atum.yaml
COPY --from=go --chown=65532:65532 /out/state /var/lib/atum
ENV ATUM_CONFIG=/etc/atum/atum.yaml
USER 65532:65532
VOLUME ["/var/lib/atum"]
EXPOSE 9090
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/usr/local/bin/atum", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/atum"]
CMD ["serve"]
