#!/usr/bin/env bash
# Installs the motebot binary from a GitHub release, after checking its checksum.
#
#   curl -fsSL https://raw.githubusercontent.com/ahmadarif-lab/motebot/main/install.sh | bash
#
# MOTEBOT_VERSION=1.2.3          a certain version instead of the latest
# MOTEBOT_INSTALL_DIR=~/.local/bin   another folder than /usr/local/bin
#
# Run it again to upgrade. It changes nothing but the binary.
set -euo pipefail

REPO=ahmadarif-lab/motebot
WORK=""

die() {
	echo "motebot: $*" >&2
	exit 1
}

fetch() {
	curl -fsSL --proto '=https' --tlsv1.2 "$@"
}

checksum() {
	if command -v sha256sum >/dev/null; then
		sha256sum -c -
	else
		shasum -a 256 -c -
	fi
}

# Everything is inside main, so a partly downloaded script does nothing.
main() {
	local os arch version dir name url line sudo=""
	case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) die "only Linux and macOS are supported" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "unsupported processor: $(uname -m)" ;;
	esac
	command -v curl >/dev/null || die "curl is required"
	command -v tar >/dev/null || die "tar is required"

	version=${MOTEBOT_VERSION:-}
	if [ -z "$version" ]; then
		# The page of the latest release redirects to its tag.
		version=$(fetch -I -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") ||
			die "could not reach GitHub"
		version=${version##*/tag/}
	fi
	version=${version#v}
	[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || die "no release found (got '$version')"

	dir=${MOTEBOT_INSTALL_DIR:-/usr/local/bin}
	name=motebot_${version}_${os}_${arch}
	url=https://github.com/$REPO/releases/download/v$version
	WORK=$(mktemp -d)
	trap 'rm -rf "$WORK"' EXIT

	echo "Downloading motebot $version for $os/$arch"
	fetch -o "$WORK/$name.tar.gz" "$url/$name.tar.gz" || die "download failed: $url/$name.tar.gz"
	fetch -o "$WORK/SHA256SUMS" "$url/SHA256SUMS" || die "download of the checksums failed"
	line=$(grep "  $name.tar.gz\$" "$WORK/SHA256SUMS") || die "no checksum for $name.tar.gz"
	(cd "$WORK" && echo "$line" | checksum >/dev/null) || die "checksum mismatch; nothing was installed"
	tar -xzf "$WORK/$name.tar.gz" -C "$WORK"

	if ! { mkdir -p "$dir" 2>/dev/null && [ -w "$dir" ]; }; then
		command -v sudo >/dev/null || die "$dir is not writable; run as root or set MOTEBOT_INSTALL_DIR"
		sudo=sudo
		echo "Writing to $dir needs sudo"
	fi
	$sudo mkdir -p "$dir"
	# Renaming replaces a binary that is in use without breaking it.
	$sudo install -m 755 "$WORK/$name/motebot" "$dir/motebot.new"
	$sudo mv -f "$dir/motebot.new" "$dir/motebot"
	echo "Installed $dir/motebot ($("$dir/motebot" version))"
	next "$os" "$dir/motebot"
}

next() {
	local os=$1 bin=$2 file bot found=""
	if [ "$os" = linux ]; then
		for file in /etc/motebot/*.json; do
			[ -e "$file" ] || continue
			bot=$(basename "$file" .json)
			[ -n "$found" ] || printf '\nTo move your services to this version:\n'
			found=yes
			echo "  sudo $bin service install $bot && sudo $bin service restart $bot"
		done
		[ -n "$found" ] || printf '\nSet up your first bot (asks a few questions, then runs as a service):\n  sudo %s onboard mybot\n' "$bin"
	else
		printf '\nSet up and run your first bot:\n  %s -dir ~/.motebot onboard mybot\n  %s -dir ~/.motebot run mybot\n' "$bin" "$bin"
	fi
}

main "$@"
