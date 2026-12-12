# Radio Tower: one container, one Go binary, SQLite in /data.
FROM golang:1.24.9-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ENV CGO_ENABLED=0
RUN go build -trimpath -ldflags="-s -w" -o /out/radio-tower ./cmd/radio-tower

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -H -u 10001 radio && mkdir -p /data && chown radio:radio /data
COPY --from=build /out/radio-tower /radio-tower
USER radio
ENV RADIO_DATA=/data RADIO_ADDR=:8170
EXPOSE 8170
HEALTHCHECK --interval=30s --timeout=5s CMD wget -qO- http://127.0.0.1:8170/healthz || exit 1
ENTRYPOINT ["/radio-tower"]
CMD ["serve"]
