ARG BUILDER
FROM ${BUILDER} AS build
WORKDIR /src
COPY . .
RUN GOWORK=off GOTOOLCHAIN=local CGO_ENABLED=0 go build -mod=readonly -trimpath -o /probe .
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /probe /probe
USER 65534:65534
ENTRYPOINT ["/probe"]
