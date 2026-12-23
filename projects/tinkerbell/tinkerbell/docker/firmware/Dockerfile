ARG BUILDER_IMAGE
FROM ${BUILDER_IMAGE} AS build

RUN dnf install -y perl-interpreter && dnf clean all
WORKDIR /build
COPY Makefile .
COPY script/ script/
RUN make snponly-x86_64.efi

FROM scratch
COPY --from=build /build/snponly-x86_64.efi /
