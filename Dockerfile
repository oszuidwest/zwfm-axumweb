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
    -o /out/axumweb . \
    && mkdir /out/data

FROM alpine:3.25

LABEL org.opencontainers.image.source="https://github.com/oszuidwest/zwfm-axumweb"
LABEL org.opencontainers.image.description="Shows and operates a D&R Axum radio console in the browser"
LABEL org.opencontainers.image.licenses="GPL-2.0-only"

COPY --from=builder /out/axumweb /usr/local/bin/axumweb
# A new volume takes over this owner.
COPY --from=builder --chown=1000:1000 /out/data /data

USER 1000:1000
ENV AXUMWEB_LISTEN=127.0.0.1:8094 AXUMWEB_DATA=/data/axumweb.json
VOLUME /data

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8094/status"]

ENTRYPOINT ["/usr/local/bin/axumweb"]
