# Build stage
FROM golang:1.24 AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY main.go ./
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o translator .

# Runtime stage
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /app/translator /translator

ENTRYPOINT ["/translator"]
