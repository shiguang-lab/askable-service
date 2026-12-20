FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/askable-service ./cmd/askable-service

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /out/askable-service /usr/local/bin/askable-service
ENV ASKABLE_DATA_DIR=/data
VOLUME ["/data"]
EXPOSE 8086
ENTRYPOINT ["/usr/local/bin/askable-service"]
