#!/bin/sh
# Run only inside a disposable Debian/Ubuntu/Fedora/openSUSE container as root.
set -eu
artifacts=${1:?artifact directory required}
version=${2:?release version required}
version=${version#v}
artifacts=$(cd "$artifacts" && pwd)
export AKESI_CONFIG_DIR=/tmp/akesi-package-user-config
mkdir -p "$AKESI_CONFIG_DIR"
printf 'preserve user configuration\n' > "$AKESI_CONFIG_DIR/lifecycle-sentinel"

if command -v apt-get >/dev/null; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get update
    apt-get install -y ca-certificates
    arch=$(dpkg --print-architecture)
    package="$artifacts/akesi_${version}-1_${arch}.deb"
    # A lower-revision fixture checks dpkg's upgrade path. It is not evidence
    # of compatibility with any third-party Debian package.
    previous=$(mktemp -d)
    dpkg-deb -R "$package" "$previous"
    sed -i "s/^Version:.*/Version: ${version}-0/" "$previous/DEBIAN/control"
    dpkg-deb --root-owner-group -b "$previous" /tmp/akesi-previous.deb
    apt-get install -y /tmp/akesi-previous.deb
    apt-get install -y "$package"
    test "$(dpkg-query -W -f='${Version}' akesi)" = "${version}-1"
    dpkg-query -S /usr/bin/akesi
elif command -v dnf >/dev/null; then
    arch=$(rpm --eval '%{_arch}')
    package="$artifacts/akesi-${version}-1.${arch}.rpm"
    dnf install -y ca-certificates
    # Exercise the existing distro package when one is available.
    if dnf -q list --available akesi >/dev/null 2>&1; then
        dnf install -y akesi
        rpm -q akesi
    else
        printf 'No repository akesi available; historical upgrade not exercised\n'
    fi
    dnf install -y "$package"
    test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' akesi)" = "${version}-1"
    rpm -qf /usr/bin/akesi
elif command -v zypper >/dev/null; then
    arch=$(rpm --eval '%{_arch}')
    package="$artifacts/akesi-${version}-1.${arch}.rpm"
    zypper --non-interactive refresh
    zypper --non-interactive install ca-certificates
    # This is an upstream download without a distro signature; the fixture
    # accepts only that local package and leaves repository checks enabled.
    zypper --non-interactive --no-gpg-checks install "$package"
    test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' akesi)" = "${version}-1"
    rpm -qf /usr/bin/akesi
else
    echo 'Unsupported lifecycle test image' >&2
    exit 1
fi

test "$(akesi --version)" = "akesi version $version"
test "$(readlink /usr/bin/croc)" = akesi
test "$(croc --version)" = "akesi version $version"
akesi --help >/dev/null
test ! -e "$AKESI_CONFIG_DIR/install.json"
before=$(sha256sum /usr/bin/akesi)
if akesi update --register-installer; then
    echo 'Package registered for standalone updates' >&2
    exit 1
fi
test ! -e "$AKESI_CONFIG_DIR/install.json"
printf '{"version":1,"method":"getcroc-installer","target":"/usr/bin/akesi"}\n' > "$AKESI_CONFIG_DIR/install.json"
akesi update
test "$(sha256sum /usr/bin/akesi)" = "$before"
if command -v apt-get >/dev/null; then
    apt-get remove -y akesi
    apt-get install -y "$package"
    apt-get purge -y akesi
elif command -v dnf >/dev/null; then
    dnf remove -y akesi
    dnf install -y "$package"
    dnf remove -y akesi
else
    zypper --non-interactive remove akesi
    zypper --non-interactive --no-gpg-checks install "$package"
    zypper --non-interactive remove akesi
fi
test ! -e /usr/bin/akesi
test ! -L /usr/bin/croc
test "$(cat "$AKESI_CONFIG_DIR/lifecycle-sentinel")" = 'preserve user configuration'
printf 'Lifecycle and self-update protection verified\n'
