# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS builder

RUN apk add --no-cache ca-certificates

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -tags timetzdata \
    -trimpath \
    -ldflags="-s -w" \
    -o /out/app .

RUN mkdir -p /out/storage/framework/cache /out/storage/logs && \
    echo "nonroot:x:65532:65532:nonroot:/:/sbin/nologin" > /out/passwd

FROM scratch

COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder /out/passwd /etc/passwd
COPY --from=builder --chown=65532:65532 /out/storage /storage
COPY --from=builder /out/app /app

USER 65532:65532
WORKDIR /

EXPOSE 8000

ENTRYPOINT ["/app"]
CMD ["serve", "--host", "0.0.0.0", "--port", "8000"]
