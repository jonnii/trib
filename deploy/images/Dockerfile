# The images that other projects run trib with. Build them from the root:
#   docker build -f deploy/images/Dockerfile --target trib -t trib .
#   docker build -f deploy/images/Dockerfile --target worker -t trib-worker .
# deploy/Dockerfile is the one for trib's own repository.
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/ ./apps/trib ./adapters/trib-*
RUN install -m 755 deploy/start /out/trib-start

FROM debian:trixie-slim AS base
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git openssh-client tini && rm -rf /var/lib/apt/lists/*
# https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/githubs-ssh-key-fingerprints
RUN echo 'github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl' > /etc/ssh/ssh_known_hosts
# Checks run as this user, who can read the repository even though root owns it.
RUN useradd --create-home --shell /bin/bash checks && git config --system safe.directory '*'
COPY --from=build /out/ /usr/local/bin/
WORKDIR /srv
ENTRYPOINT ["tini", "--", "trib-start"]

# Runs checks. mise installs the tools in a project's mise.toml when a check first needs them,
# and they stay for the next ones. A project that needs more builds its own image from this one.
FROM base AS worker
RUN apt-get update && apt-get install -y --no-install-recommends \
	build-essential curl git-lfs gnupg jq libssl-dev pkg-config procps python3 unzip xz-utils zip \
	&& rm -rf /var/lib/apt/lists/*
COPY --from=jdxcode/mise:2026.12.16 /usr/local/bin/mise /usr/local/bin/mise
# A worker runs what the project says anyway, so there is nothing to gain from asking first.
RUN mkdir -p /etc/mise && printf '[settings]\ntrusted_config_paths = ["/"]\n' > /etc/mise/config.toml
# No way back to root for the checks.
RUN find / -xdev -type f -perm /6000 -exec chmod a-s {} +
ENV TRIB_WITH="mise exec --"
CMD ["work"]

FROM base AS trib
RUN find / -xdev -type f -perm /6000 -exec chmod a-s {} +
ARG VERSION
ENV TRIB_VERSION=$VERSION
CMD ["watch"]
