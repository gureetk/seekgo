# SPDX-License-Identifier: AGPL-3.0-or-later
#
# The Seekgo container image. Nothing is compiled here. CI builds the
# static binaries once, from the release dependency set, and this file only
# copies the one for the target platform in.
#
# Build context: a directory holding seekgo-linux-amd64, seekgo-linux-arm64,
# LICENSE and an empty directory named cache. CI makes it from the build
# job's output:
#
#   sh .github/scripts/image-context.sh dist ctx
#   docker buildx build -f Dockerfile --platform linux/amd64,linux/arm64 ctx
#
# There is no shell and no certificates file in the image. The binary
# carries its own CA roots.
FROM scratch

ARG TARGETARCH
ARG VERSION=dev
ARG REVISION=unknown

LABEL org.opencontainers.image.title="Seekgo" \
      org.opencontainers.image.description="A small, private metasearch engine" \
      org.opencontainers.image.source="https://github.com/gureetk/seekgo" \
      org.opencontainers.image.licenses="AGPL-3.0-or-later" \
      org.opencontainers.image.revision="${REVISION}" \
      org.opencontainers.image.version="${VERSION}"

COPY --chmod=0755 seekgo-linux-${TARGETARCH} /seekgo
COPY --chmod=0644 LICENSE /LICENSE
# The cache directory belongs to the user below, so that a fresh named
# volume mounted on it is writable. The first COPY makes /var and
# /var/cache root's: a COPY gives the directories it creates on the way the
# owner and the mode it was asked for.
COPY --chmod=0755 cache/ /var/cache/
COPY --chown=65532:65532 --chmod=0750 cache/ /var/cache/seekgo/

USER 65532:65532
# A published port only reaches a server that listens on every interface.
ENV SEEKGO_LISTEN=0.0.0.0:8087
EXPOSE 8087
ENTRYPOINT ["/seekgo"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --start-interval=2s --retries=3 \
    CMD ["/seekgo","-healthcheck"]
