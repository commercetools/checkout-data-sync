# --- build stage ---
FROM golang:1.21-alpine AS builder

WORKDIR /build

# Download dependencies first (layer-cached until go.mod/go.sum change).
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags="-s -w" \
    -o checkout-cloud-sync .

# --- runtime stage ---
FROM alpine:3.19

# ca-certificates is required for TLS connections to the commercetools APIs.
RUN apk --no-cache add ca-certificates

WORKDIR /app

COPY --from=builder /build/checkout-cloud-sync .

# Mount your config.yml at /app/config.yml via a volume (see README).
# Credentials must never be baked into the image.
ENTRYPOINT ["./checkout-cloud-sync"]
CMD ["--config", "config.yml"]
