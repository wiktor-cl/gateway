# Build context is the module root (see docker-compose.yml).
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/mockbackend ./cmd/mockbackend

FROM alpine:3.20
RUN adduser -D -u 10001 appuser
COPY --from=build /out/mockbackend /usr/local/bin/mockbackend
USER appuser
ENTRYPOINT ["/usr/local/bin/mockbackend"]
