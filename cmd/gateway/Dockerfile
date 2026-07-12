# Build context is the module root (see docker-compose.yml).
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/gateway ./cmd/gateway

FROM alpine:3.20
RUN adduser -D -u 10001 appuser
COPY --from=build /out/gateway /usr/local/bin/gateway
COPY config/gateway.yaml /app/config/gateway.yaml
USER appuser
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/gateway", "-config", "/app/config/gateway.yaml"]
