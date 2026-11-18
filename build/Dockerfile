# Stage 1: Build Go Binary
FROM golang:1.27-alpine AS builder
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o workaway ./cmd/workaway/main.go

# Stage 2: Minimal Runtime Image
FROM alpine:3.20
WORKDIR /app

COPY --from=builder /app/workaway .
COPY --from=builder /app/config ./config

EXPOSE 8080 9090
CMD ["./workaway"]