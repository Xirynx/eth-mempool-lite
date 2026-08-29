# syntax=docker/dockerfile:1
FROM golang:1.25-bookworm AS build

WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags='-s -w' \
    -o /out/eth-mempool-lite . \
 && mkdir -p /out/data \
 && chown 65532:65532 /out/data

FROM scratch
COPY --from=build /out/eth-mempool-lite /eth-mempool-lite
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
VOLUME ["/data"]
EXPOSE 30304/tcp 30304/udp
ENTRYPOINT ["/eth-mempool-lite"]
CMD ["--datadir", "/data", "--listen", "0.0.0.0:30304"]
