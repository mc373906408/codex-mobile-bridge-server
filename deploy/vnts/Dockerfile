FROM debian:bookworm-slim AS download
RUN apt-get update && apt-get install --no-install-recommends -y ca-certificates curl \
 && curl --fail --location --silent --show-error \
    https://github.com/vnt-dev/vnts/releases/download/v2.0.9/vnts2-x86_64-unknown-linux-musl-v2.0.9 -o /vnts2 \
 && echo 'a62e00373e40044cc9f6ed63502962c0009a32ad3b29c48bd1df4b493bec7998  /vnts2' | sha256sum -c - \
 && chmod 0555 /vnts2

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.source="https://github.com/vnt-dev/vnts"
LABEL org.opencontainers.image.version="2.0.9"
LABEL org.opencontainers.image.revision="84bbe73e8e3d7bb7875bbbc746f1331a6103d10f"
COPY --from=download /vnts2 /vnts2
COPY config.toml /vnts/config.toml
COPY log4rs.yaml /vnts/logs/log4rs.yaml
WORKDIR /vnts
USER 65532:65532
ENTRYPOINT ["/vnts2", "--conf", "/vnts/config.toml"]
