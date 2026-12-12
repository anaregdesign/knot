FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build

WORKDIR /src
ENV GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN go mod download
COPY internal/ internal/
COPY pb/ pb/
COPY store/ store/
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build -mod=readonly -trimpath -buildvcs=false -o /out/knot-store ./store/cmd/knot-store \
    && mkdir /out/data

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/anaregdesign/knot"
COPY --from=build /out/knot-store /usr/local/bin/knot-store
COPY --from=build --chown=65532:65532 /out/data/ /var/lib/knot/
USER 65532:65532
EXPOSE 8443/tcp
ENTRYPOINT ["/usr/local/bin/knot-store"]
