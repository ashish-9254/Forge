# Tracker (Go). Build from the repo root, because the Go types are generated from contracts/:
#   docker compose build tracker

FROM golang:1.27-alpine AS build
RUN apk add --no-cache git
# The generators the contracts need (see the header of contracts/buf.gen.go.yaml).
RUN go install github.com/bufbuild/buf/cmd/buf@latest \
 && go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest
WORKDIR /src/services/tracker
COPY services/tracker/go.mod services/tracker/go.sum ./
# protoc-gen-go is installed at the version go.mod pins, so it matches the runtime library.
RUN go mod download \
 && go install google.golang.org/protobuf/cmd/protoc-gen-go
COPY contracts /src/contracts
COPY services/tracker ./
RUN buf generate ../../contracts --template ../../contracts/buf.gen.go.yaml
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/tracker .

FROM alpine:3
RUN addgroup -S forge && adduser -S -G forge -u 10001 forge \
 && mkdir /data && chown forge:forge /data
COPY --from=build /out/tracker /usr/local/bin/tracker
USER forge
WORKDIR /data
ENV GRPC_PORT=9002 KEYS_FILE=/data/keys-cache.json
EXPOSE 9002
ENTRYPOINT ["tracker"]
