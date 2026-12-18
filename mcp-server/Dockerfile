# Crewline tool server (Go, MCP-style HTTP JSON) — tool implementations + session memory.
# Multi-stage: build a static binary, then ship it on a tiny distroless image.
FROM golang:1.25 AS build

WORKDIR /src
COPY . .
# stdlib-only, no external modules; CGO off so it runs on distroless/static.
RUN CGO_ENABLED=0 go build -o /out/server .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/server /app/server

EXPOSE 8083

# The binary's only subcommand is "serve" (see main.go). STAFFING_API_URL and
# MCP_PORT are injected by docker-compose.
ENTRYPOINT ["/app/server"]
CMD ["serve"]
