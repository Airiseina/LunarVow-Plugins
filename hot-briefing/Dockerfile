FROM golang:1.26-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -mod=vendor -trimpath -ldflags="-s -w" -o /out/briefing .

FROM alpine:3.23
RUN addgroup -S -g 10001 briefing && adduser -S -D -H -u 10001 -G briefing briefing
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
WORKDIR /app
RUN mkdir -p /app/data /app/config && chown -R 10001:10001 /app
COPY --from=build /out/briefing /usr/local/bin/briefing
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/briefing"]
