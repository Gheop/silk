FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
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
