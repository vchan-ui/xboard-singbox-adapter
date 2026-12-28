# Build sing-box with V2Ray API stats enabled, then build the adapter.
FROM golang:1.23-bookworm AS singbox-builder
ARG SINGBOX_VERSION=v1.12.0
COPY patches/sing-box-v1.12.0.patch /tmp/sing-box-xboard.patch
RUN git clone --depth 1 --branch ${SINGBOX_VERSION} https://github.com/SagerNet/sing-box.git /src/sing-box \
 && git -C /src/sing-box apply /tmp/sing-box-xboard.patch
WORKDIR /src/sing-box
RUN CGO_ENABLED=0 go build -tags with_v2ray_api -trimpath -ldflags "-s -w" -o /out/sing-box ./cmd/sing-box

FROM golang:1.23-bookworm AS adapter-builder
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY main.go web.go ./
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/xboard-adapter .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home /var/lib/xboard-adapter adapter \
 && mkdir -p /etc/sing-box /var/lib/xboard-adapter /etc/xboard/certs \
 && chown -R adapter:adapter /etc/sing-box /var/lib/xboard-adapter /etc/xboard
COPY --from=singbox-builder /out/sing-box /usr/local/bin/sing-box
COPY --from=adapter-builder /out/xboard-adapter /usr/local/bin/xboard-adapter
USER adapter
ENTRYPOINT ["/usr/local/bin/xboard-adapter"]
