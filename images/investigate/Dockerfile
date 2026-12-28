# syntax=docker/dockerfile:1
#
# Image d'enquête de night-shift : le binaire night-shift, Claude Code,
# kubectl et les lectures « metrics » (PromQL) et « logs » (LogsQL). Aucun
# réglage de déploiement : adresses, consigne, identifiants et liste de sortie
# sont montés ou passés à l'exécution. Ni gh, ni git, ni skills : une enquête
# ne parle à aucune forge.

FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
	-ldflags "-s -w -X github.com/UnPoilTefal/night-shift/internal/version.Version=${VERSION}" \
	-o /out/night-shift ./cmd/night-shift

FROM registry.k8s.io/kubectl:v1.36.4@sha256:b8d523e7b8cdc5e3caa0f8891ee9f504abf137dec786e6e0ddd33e4f272c2f13 AS kubectl

FROM node:26.15.1-trixie-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e
# renovate: datasource=npm depName=@anthropic-ai/claude-code
ARG CLAUDE_CODE_VERSION=2.1.358
RUN apt-get update \
	&& apt-get install -y --no-install-recommends ca-certificates \
	&& rm -rf /var/lib/apt/lists/*
RUN npm install --global "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
	&& npm cache clean --force
COPY --from=kubectl /bin/kubectl /usr/local/bin/kubectl
COPY --from=build /out/night-shift /usr/local/bin/night-shift
# Les deux commandes de lecture que la consigne nomme.
RUN for c in metrics logs; do \
		printf '#!/bin/sh\nexec night-shift investigate %s "$@"\n' "$c" > "/usr/local/bin/$c" \
		&& chmod 0755 "/usr/local/bin/$c" || exit 1; \
	done

# La sortie réseau de l'agent est fermée sauf liste blanche : ni mise à jour
# automatique, ni télémétrie.
ENV CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 \
	DISABLE_AUTOUPDATER=1

RUN useradd --uid 65532 --user-group --create-home --home-dir /home/nightshift --shell /usr/sbin/nologin nightshift
# Point de montage du volume du résultat : un volume nommé neuf prend le
# propriétaire du dossier de l'image.
RUN install -d -o 65532 -g 65532 -m 0755 /out
USER 65532:65532
ENV HOME=/home/nightshift
WORKDIR /home/nightshift
CMD ["night-shift"]
