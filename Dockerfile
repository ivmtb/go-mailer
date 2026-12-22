# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/go-mailer ./cmd/go-mailer

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -H -u 10001 mailer \
 && mkdir -p /data && chown mailer:mailer /data
COPY --from=build /out/go-mailer /usr/local/bin/go-mailer
USER mailer
ENV DATA_DIR=/data HTTP_ADDR=:8080 SMTP_ADDR=:587 SMTPS_ADDR=:465
VOLUME ["/data"]
EXPOSE 8080 587 465
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["go-mailer", "healthcheck"]
ENTRYPOINT ["go-mailer"]
