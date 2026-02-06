FROM golang:1.25-alpine AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 GOOS=linux go build -o wg-kube .

FROM alpine:3.21

RUN apk add --no-cache \
    wireguard-tools \
    iproute2 \
    iptables \
    kmod

COPY --from=builder /app/wg-kube /usr/local/bin/wg-kube

ENTRYPOINT ["/usr/local/bin/wg-kube"]
