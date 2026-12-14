# Built by the platform with Docker's legacy builder, like examples/hello.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /worker .
# The data folder, owned by the user the program runs as. Docker fills a new
# data volume from the image's folder at the mount point, ownership included,
# so the program can write to the volume. (Distroless has no shell to make it
# in the final stage.)
RUN mkdir /data && touch /data/.keep

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build --chown=65532:65532 /data /data
COPY --from=build /worker /worker
ENTRYPOINT ["/worker"]
