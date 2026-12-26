FROM golang:1.27.5-alpine3.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . .
RUN CGO_ENABLED=0 go build -mod=readonly -buildvcs=false -trimpath -ldflags="-s -w" -o /out/harmony .

FROM alpine:3.25.1
COPY --from=build /out/harmony /usr/local/bin/harmony
COPY LICENSE THIRD_PARTY.md /usr/share/doc/harmony/
COPY notices/ /usr/share/doc/harmony/notices/
# Docker copies this directory and its ownership into a new named volume.
RUN mkdir /data && touch /data/.initialized && chown -R 10001:10001 /data && chmod 0700 /data
USER 10001:10001
ENV HARMONY_DATA=/data
EXPOSE 9394
HEALTHCHECK --interval=15s --timeout=4s --start-period=5s --retries=3 \
  CMD ["wget", "-q", "-O", "/dev/null", "http://127.0.0.1:9394/healthz"]
ENTRYPOINT ["harmony"]
