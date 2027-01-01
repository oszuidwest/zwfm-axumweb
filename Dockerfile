FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.24 AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-s -w -X github.com/oszuidwest/zwfm-axumweb/internal/web.Version=${VERSION}" \
    -o /out/axumweb .

FROM alpine:3.25

RUN apk --no-cache upgrade

COPY --from=builder /out/axumweb /usr/local/bin/axumweb

USER 1000:1000
# After USER, so that this user owns the folder and a new volume on it.
WORKDIR /data

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8094/status"]

ENTRYPOINT ["/usr/local/bin/axumweb"]
