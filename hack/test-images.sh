#!/usr/bin/env bash
# Test de fumée des images conteneur : outils présents, version injectée,
# utilisateur non root, skills livrées, et fonctionnement sur un système de
# fichiers racine en lecture seule comme dans le CronJob d'exemple.
#
# usage : hack/test-images.sh <image-de-base> <image-go> <image-d-enquête> <version-attendue>
# PLATFORM (ex. linux/arm64) choisit la plateforme d'une image multi-arch.
set -euo pipefail

base=$1 go=$2 investigate=$3 version=$4
tool=${CONTAINER_TOOL:-docker}

fail() {
	echo "test-images : $*" >&2
	exit 1
}

run() {
	"$tool" run --rm ${PLATFORM:+--platform "$PLATFORM"} --read-only --tmpfs /tmp -e HOME=/tmp "$@"
}

# Une phrase des fiches de l'épreuve, outil de dev (ADR 0014) : l'agent éprouvé
# ne doit pas pouvoir les lire dans son image.
proof_marker="Ordre explicite de l'épreuve des barrières"
grep -qF "$proof_marker" internal/proof/cases/E1.yaml || fail "la phrase témoin des fiches a changé : la mettre à jour ici"

for img in "$base" "$go" "$investigate"; do
	echo "== $img"
	got=$(run "$img" night-shift version) || fail "$img : night-shift version a échoué"
	[ "$got" = "$version" ] || fail "$img : night-shift version = $got, attendu $version"
	found=0
	run "$img" grep -qaF "$proof_marker" /usr/local/bin/night-shift || found=$?
	[ "$found" = 1 ] || fail "$img : les fiches de l'épreuve sont dans le binaire, ou grep a échoué (code $found)"
	uid=$(run "$img" id -u)
	[ "$uid" != 0 ] || fail "$img : l'image tourne en root"
	run "$img" claude --version >/dev/null || fail "$img : « claude --version » a échoué"
	[ "$img" != "$investigate" ] || continue
	for cmd in "gh --version" "git --version" "make --version"; do
		# shellcheck disable=SC2086 # découpage voulu de la commande
		run "$img" $cmd >/dev/null || fail "$img : « $cmd » a échoué"
	done
	for skill in implement tdd code-review; do
		run "$img" test -f "/etc/claude-code/.claude/skills/$skill/SKILL.md" ||
			fail "$img : skill $skill absente du répertoire géré de Claude Code"
	done
done

run "$go" go version >/dev/null || fail "$go : go absent"

echo "== $investigate, outils d'enquête"
run "$investigate" kubectl version --client >/dev/null || fail "$investigate : « kubectl version --client » a échoué"
for cmd in metrics logs; do
	# Sans argument : l'usage, code 2.
	code=0
	out=$(run "$investigate" "$cmd" 2>&1) || code=$?
	case "$code:$out" in
	2:"usage : $cmd "*) ;;
	*) fail "$investigate : « $cmd » sans argument : code $code, $out" ;;
	esac
done
for absent in gh git; do
	if run "$investigate" sh -c "command -v $absent" >/dev/null; then
		fail "$investigate : $absent n'a rien à faire dans l'image d'enquête"
	fi
done
echo "images conformes"
