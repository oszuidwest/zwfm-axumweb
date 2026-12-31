FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.24 AS builder

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-s -w -X github.com/oszuidwest/zwfm-axumweb/internal/web.Version=${VERSION}" \
    -o /out/axumweb .

FROM alpine:3.25

LABEL org.opencontainers.image.source="https://github.com/oszuidwest/zwfm-axumweb"
LABEL org.opencontainers.image.description="Shows and operates a D&R Axum radio console in the browser"
LABEL org.opencontainers.image.licenses="GPL-2.0-only"

COPY --from=builder /out/axumweb /usr/local/bin/axumweb

USER 1000:1000
# After USER, so that this user owns the folder and a new volume on it.
WORKDIR /data
VOLUME /data

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8094/status"]

ENTRYPOINT ["/usr/local/bin/axumweb"]
