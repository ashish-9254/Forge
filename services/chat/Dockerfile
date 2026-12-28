# Chat (Rust). Build from the repo root, because the Rust types are generated from contracts/:
#   docker compose build chat

FROM rust:1.100-slim-trixie AS build
WORKDIR /src/services/chat
COPY contracts /src/contracts
COPY services/chat/Cargo.toml services/chat/Cargo.lock services/chat/build.rs ./
COPY services/chat/src ./src
COPY services/chat/migrations ./migrations
# The cache mounts keep compiled dependencies between builds. The binary is copied out,
# because a cache mount is not part of the image.
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/src/services/chat/target \
    cargo build --release --locked && cp target/release/chat /usr/local/bin/chat

FROM debian:trixie-slim
RUN useradd --system --uid 10001 forge && mkdir /data && chown forge /data
COPY --from=build /usr/local/bin/chat /usr/local/bin/chat
USER forge
WORKDIR /data
ENV GRPC_PORT=9003 WS_PORT=8081 KEYS_FILE=/data/keys-cache.json
EXPOSE 9003 8081
ENTRYPOINT ["chat"]
