FROM golang:1.26-trixie AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 GOOS=linux go build -o indexer-api .

FROM debian:trixie-slim
LABEL project=filecoin-api-new
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --no-create-home app
WORKDIR /app
COPY --from=builder /app/indexer-api .
USER app
EXPOSE 8080
CMD ["./indexer-api"]