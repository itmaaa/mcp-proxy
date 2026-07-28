FROM golang:1.24.3-alpine AS build

WORKDIR /build

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=bind,target=. \
    CGO_ENABLED=0 go build  \
    -o /bin/mcp-proxy ./cmd/mcp-proxy

FROM gcr.io/distroless/base-debian12

WORKDIR /app

COPY --from=build /bin/mcp-proxy .

COPY config.yaml .


ENTRYPOINT ["./mcp-proxy"]
CMD ["--mode=stdio"]
