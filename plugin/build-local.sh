#!/bin/sh
# Builds the dde-session-shell login plugin without CMake, for the host
# architecture.
#
# On a normal development machine with qt6-base-dev installed:
#   ./build-local.sh
# With a local Qt development sysroot extracted from the distro packages:
#   QT_HEADERS=/path/to/include/x86_64-linux-gnu/qt6 \
#   MOC=/path/to/libexec/moc \
#   QT_LIBDIR=/path/to/lib/x86_64-linux-gnu ./build-local.sh
set -eu

here=$(cd "$(dirname "$0")" && pwd)
out=${OUT:-"$here/build"}

multiarch=${MULTIARCH:-$(dpkg-architecture -qDEB_HOST_MULTIARCH 2>/dev/null || gcc -print-multiarch 2>/dev/null || true)}
qt_headers=${QT_HEADERS:-"/usr/include/${multiarch}/qt6"}
libdir=${QT_LIBDIR:-"/usr/lib/${multiarch}"}

moc=${MOC:-}
if [ -z "$moc" ]; then
    for candidate in /usr/lib/qt6/libexec/moc /usr/lib/qt6/bin/moc; do
        if [ -x "$candidate" ]; then
            moc=$candidate
            break
        fi
    done
fi
if [ -z "$moc" ]; then
    moc=$(command -v moc 2>/dev/null || true)
fi
if [ -z "$moc" ]; then
    echo "moc not found; install qt6-base-dev-tools or set MOC=" >&2
    exit 1
fi

if [ ! -d "$qt_headers" ]; then
    echo "Qt headers not found at $qt_headers; install qt6-base-dev or set QT_HEADERS=" >&2
    exit 1
fi

mkdir -p "$out"

"$moc" -I"$here" -I"$here/include" -I"$qt_headers" \
    "$here/deepinlockwidget.h" -o "$out/moc_deepinlockwidget.cpp"
"$moc" -I"$here" -I"$here/include" -I"$qt_headers" \
    "$here/deepinlockloginmodule.h" -o "$out/moc_deepinlockloginmodule.cpp"

g++ -std=c++17 -fPIC -shared -O2 -DNDEBUG -Wall -Wextra \
    -DQT_CORE_LIB -DQT_GUI_LIB -DQT_WIDGETS_LIB -DQT_DBUS_LIB \
    -I"$qt_headers" \
    -I"$qt_headers/QtCore" \
    -I"$qt_headers/QtGui" \
    -I"$qt_headers/QtWidgets" \
    -I"$qt_headers/QtDBus" \
    -I"$here/include" \
    -I"$here" \
    "$here/deepinlockwidget.cpp" \
    "$here/deepinlockloginmodule.cpp" \
    "$out/moc_deepinlockwidget.cpp" \
    "$out/moc_deepinlockloginmodule.cpp" \
    "$libdir/libQt6Widgets.so.6" \
    "$libdir/libQt6Gui.so.6" \
    "$libdir/libQt6DBus.so.6" \
    "$libdir/libQt6Core.so.6" \
    -Wl,--no-undefined -s \
    -o "$out/libdss-deepinlock-plugin.so"

echo "built $out/libdss-deepinlock-plugin.so"
