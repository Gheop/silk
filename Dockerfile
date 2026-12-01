FROM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /silk ./cmd/silk

FROM scratch
COPY --from=build /silk /silk
# The binary reads stdin or a file and writes stdout: no reason to be root.
USER 65534:65534
ENTRYPOINT ["/silk"]
