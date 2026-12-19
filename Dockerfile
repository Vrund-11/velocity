FROM golang:1.26-alpine AS builder
WORKDIR /src

ARG SERVICE
ARG VERSION=dev

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY db/ ./db/
COPY gen/ ./gen/
COPY internal/ ./internal/

RUN test -n "$SERVICE" && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/app ./cmd/${SERVICE}

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/app /app
USER nonroot:nonroot
ENTRYPOINT ["/app"]
