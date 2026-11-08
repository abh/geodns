FROM alpine:3.23

RUN apk add --no-cache ca-certificates

RUN addgroup -g 1000 geodns && adduser -u 1000 -D -G geodns geodns

COPY dist/geodns_linux_amd64_v1/geodns /usr/local/bin/geodns

USER geodns

ENTRYPOINT ["/usr/local/bin/geodns"]
