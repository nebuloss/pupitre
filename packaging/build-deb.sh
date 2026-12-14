#!/bin/sh
# Build the pupitre Debian package.
#
#   packaging/build-deb.sh [VERSION [ARCH]]
#
# VERSION defaults to the version of the checked-out commit ("1.2.0" on tag
# v1.2.0, otherwise "0.0.0~gitYYYYMMDD.<sha>"); ARCH (a Debian architecture:
# amd64, arm64, armhf) defaults to amd64. The binaries are static (no cgo),
# so the package has no dependencies. Output goes to dist/.
set -eu

cd "$(dirname "$0")/.."

version=${1:-}
arch=${2:-amd64}

if [ -z "$version" ]; then
	if tag=$(git describe --tags --exact-match 2>/dev/null); then
		version=${tag#v}
	elif sha=$(git rev-parse --short HEAD 2>/dev/null); then
		version="0.0.0~git$(git log -1 --format=%cd --date=format:%Y%m%d).$sha"
	else
		version=0.0.0~dev
	fi
fi
case $version in
[0-9]*) ;;
*)
	echo "version must start with a digit: $version" >&2
	exit 1
	;;
esac

case $arch in
amd64) goarch=amd64 goarm= ;;
arm64) goarch=arm64 goarm= ;;
armhf) goarch=arm goarm=7 ;;
*)
	echo "unsupported architecture: $arch" >&2
	exit 1
	;;
esac

root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
pkg="$root/pupitre_${version}_$arch"

mkdir -p "$pkg/DEBIAN" "$pkg/usr/bin" "$pkg/etc/pupitre/conf.d" \
	"$pkg/lib/systemd/system" "$pkg/lib/udev/rules.d" \
	"$pkg/usr/share/doc/pupitre/examples"

for cmd in pupitre sdtool; do
	CGO_ENABLED=0 GOOS=linux GOARCH=$goarch GOARM=$goarm \
		go build -trimpath -ldflags "-s -w -X main.version=$version" \
		-o "$pkg/usr/bin/$cmd" "./cmd/$cmd"
done

install -m 644 packaging/pupitre.json "$pkg/etc/pupitre/config.json"
install -m 644 packaging/pupitre.service "$pkg/lib/systemd/system/pupitre.service"
install -m 644 packaging/70-streamdeck.rules "$pkg/lib/udev/rules.d/70-streamdeck.rules"
install -m 644 README.md "$pkg/usr/share/doc/pupitre/README.md"
install -m 644 deploy/pupitre.json "$pkg/usr/share/doc/pupitre/examples/pupitre.json"
install -m 755 packaging/debian/preinst packaging/debian/postinst packaging/debian/prerm packaging/debian/postrm "$pkg/DEBIAN/"
echo /etc/pupitre/config.json >"$pkg/DEBIAN/conffiles"
chmod -R u=rwX,go=rX "$pkg"

size=$(du -sk --exclude=DEBIAN "$pkg" | cut -f1)
cat >"$pkg/DEBIAN/control" <<EOF
Package: pupitre
Version: $version
Architecture: $arch
Maintainer: nebuloss <guillaume.chaye@gmail.com>
Installed-Size: $size
Section: admin
Priority: optional
Homepage: https://github.com/nebuloss/pupitre
Description: Stream Deck control desk for Proxmox VMs
 pupitre turns an Elgato Stream Deck into a front panel for a Proxmox host:
 start, shut down and switch VMs with safe holds, and watch host CPU, memory
 and temperatures. Also ships sdtool, a command line tool for Stream Decks.
EOF

mkdir -p dist
dpkg-deb --root-owner-group --build "$pkg" "dist/pupitre_${version}_$arch.deb" >/dev/null
echo "dist/pupitre_${version}_$arch.deb"
