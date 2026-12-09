# syntax=docker/dockerfile:1

FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/nodepanel ./cmd/nodepanel

FROM alpine:3.21
ARG TARGETARCH=amd64
ARG SINGBOX_VERSION=1.14.2
ARG SINGBOX_RELEASE_TAG=v1.0.8
RUN apk add --no-cache ca-certificates tzdata curl tar openssl \
    && curl -fsSL "https://github.com/Enteral11/nodepanel/releases/download/${SINGBOX_RELEASE_TAG}/sing-box-${SINGBOX_VERSION}-linux-${TARGETARCH}.tar.gz" -o /tmp/sb.tar.gz \
    && tar -xzf /tmp/sb.tar.gz -C /tmp \
    && mv "/tmp/sing-box-${SINGBOX_VERSION}-linux-${TARGETARCH}/sing-box" /usr/local/bin/sing-box \
    && chmod +x /usr/local/bin/sing-box \
    && rm -rf /tmp/sb.tar.gz "/tmp/sing-box-${SINGBOX_VERSION}-linux-${TARGETARCH}"

COPY --from=builder /out/nodepanel /usr/local/bin/nodepanel

ENV IVPN_DATA_DIR=/etc/nodepanel
VOLUME ["/etc/nodepanel"]
EXPOSE 2083/tcp 443/tcp 443/udp

ENTRYPOINT ["/usr/local/bin/nodepanel"]
CMD ["serve", "--http", "--addr", "0.0.0.0:2083"]
