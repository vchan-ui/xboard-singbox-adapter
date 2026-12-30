# Build sing-box with V2Ray API stats enabled, then build the adapter.
FROM golang:1.26.11-bookworm AS singbox-builder
ARG SINGBOX_REPOSITORY=https://github.com/vchan-ui/sing-box.git
ARG SINGBOX_COMMIT=40183dd001a07a1556ecd4994e1c2c5b87f917de
RUN git init /src/sing-box \
 && git -C /src/sing-box remote add origin ${SINGBOX_REPOSITORY} \
 && git -C /src/sing-box fetch --depth 1 origin ${SINGBOX_COMMIT} \
 && git -C /src/sing-box checkout --detach FETCH_HEAD
WORKDIR /src/sing-box
RUN CGO_ENABLED=0 go build -tags with_v2ray_api -trimpath -ldflags "-s -w" -o /out/sing-box ./cmd/sing-box

FROM golang:1.26.11-bookworm AS adapter-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go web.go ws_client.go ./
COPY web ./web
RUN go mod tidy && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/xboard-adapter .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home /var/lib/xboard-adapter adapter \
 && mkdir -p /etc/sing-box /var/lib/xboard-adapter /etc/xboard/certs \
 && chown -R adapter:adapter /etc/sing-box /var/lib/xboard-adapter /etc/xboard
COPY --from=singbox-builder /out/sing-box /usr/local/bin/sing-box
COPY --from=adapter-builder /out/xboard-adapter /usr/local/bin/xboard-adapter
USER adapter
ENTRYPOINT ["/usr/local/bin/xboard-adapter"]
