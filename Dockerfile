ARG GO_VERSION=1.27.3
ARG RUST_VERSION=1.99.1
FROM golang:${GO_VERSION}-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -buildvcs=false -mod=readonly -trimpath -ldflags="-s -w" -o /out/bridge-server ./cmd/bridge-server

FROM rust:${RUST_VERSION}-alpine AS vnt-build
RUN apk add --no-cache build-base git
WORKDIR /src/bridge-vnt
COPY third_party/bridge-vnt/ ./
RUN cargo build --locked --release --bin bridge-vnt

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.licenses="AGPL-3.0-only"
COPY --from=build /out/bridge-server /bridge-server
COPY --from=vnt-build /src/bridge-vnt/target/release/bridge-vnt /bridge-vnt
COPY LICENSE NOTICE /usr/share/licenses/bridge-server/
COPY third_party/bridge-vnt/LICENSE /usr/share/licenses/bridge-vnt/LICENSE
COPY third_party/bridge-vnt/vendor/vnt-core/LICENSE /usr/share/licenses/bridge-vnt/VNT-Apache-2.0.txt
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/bridge-server"]
CMD ["serve"]
