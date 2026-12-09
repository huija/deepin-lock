#!/bin/sh
# Builds the single distribution .deb: the Go app plus the
# dde-session-shell lock-screen plugin.
#
# Run it on the target architecture (amd64, arm64, loong64, ...): both the
# Go binary and the native Qt plugin are compiled for the host.
#
# Requirements:
#   - Go toolchain and `go tool mygo`
#   - g++ / build-essential and Qt 6 development headers (qt6-base-dev)
#   - dpkg-deb, dpkg-dev
#
# A local Qt development sysroot can be used instead:
#   QT_HEADERS=/path/to/qt6/include MOC=/path/to/moc \
#   QT_LIBDIR=/path/to/lib ./packaging/build-deb.sh
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

arch=$(dpkg --print-architecture)
version=$(sed -n 's/^[[:space:]]*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' mygo.json | head -n1)
if [ -z "$version" ]; then
    echo "cannot read version from mygo.json" >&2
    exit 1
fi

echo "==> building Go app (mygo) for $arch"
go tool mygo build

echo "==> building lock-screen plugin for $arch"
OUT="$root/plugin/build" ./plugin/build-local.sh

base_deb=$(find build -maxdepth 2 -type f -name "deepin-lock_${version}_*.deb" -print -quit)
if [ -z "$base_deb" ]; then
    echo "no deepin-lock_${version}_*.deb after mygo build" >&2
    exit 1
fi

out_dir="build/linux-${arch}"
deb="$out_dir/deepin-lock_${version}_${arch}.deb"
mkdir -p "$out_dir"

echo "==> adding plugin to $base_deb"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
dpkg-deb -R "$base_deb" "$work/pkg"

install -Dm755 "$root/plugin/build/libdss-deepinlock-plugin.so" \
    "$work/pkg/usr/lib/dde-session-shell/modules/libdss-deepinlock-plugin.so"

# Reload dde-lock in logged-in, unlocked sessions so the plugin is live
# without a logout (and unload it on removal). See the scripts for the
# safety checks.
install -Dm755 "$root/packaging/deepin-lock.postinst" "$work/pkg/DEBIAN/postinst"
install -Dm755 "$root/packaging/deepin-lock.postrm" "$work/pkg/DEBIAN/postrm"

# mygo should already use the host architecture; make the control field and
# the file name agree even when it does not.
control="$work/pkg/DEBIAN/control"
sed -i "s|^Architecture:.*|Architecture: $arch|" "$control"

# The plugin needs the Qt 6 runtime; dde-session-shell already pulls it in,
# but make it explicit for the single-package install.
depends=$(sed -n 's/^Depends:[[:space:]]*//p' "$control")
case ",$depends," in
    *,libqt6core6,*) ;;
    *) depends="$depends, libqt6core6, libqt6gui6, libqt6widgets6, libqt6dbus6" ;;
esac
sed -i "s|^Depends:.*|Depends: $depends|" "$control"
if ! grep -q '^Recommends:' "$control"; then
    sed -i '/^Depends:/a Recommends: dde-session-shell' "$control"
fi

installed_size=$(du -sk --exclude=DEBIAN "$work/pkg" | cut -f1)
sed -i "s|^Installed-Size:.*|Installed-Size: $installed_size|" "$control"

# dpkg-deb does not generate md5sums for us; rebuild it so the package is
# consistent after adding the plugin.
(
    cd "$work/pkg"
    find . -type f ! -path './DEBIAN/*' -printf '%P\0' \
        | sort -z \
        | xargs -0 md5sum > DEBIAN/md5sums
)

dpkg-deb --build --root-owner-group "$work/pkg" "$deb" >/dev/null

if [ "$base_deb" != "$deb" ]; then
    rm -f "$base_deb"
fi

echo "==> done"
echo "$root/$deb"
dpkg-deb -I "$deb" | sed -n '1,20p'
