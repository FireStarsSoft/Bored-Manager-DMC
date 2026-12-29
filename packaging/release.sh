#!/bin/sh
# Makes the files of a release, on Linux or in Git Bash:
#
#   packaging/release.sh 0.3.0 [folder]
#
# They come into a new folder, dist/release-0.3.0 without the second word. Nothing is sent anywhere. The release on GitHub needs the tag
# v0.3.0 and all of these files under these names: install.sh and install.ps1 look for them. It must not be a pre-release, because GitHub
# never takes one of those for the newest.
set -eu

cd "$(dirname "$0")/.."
version=${1:-}
version=${version#v}
case $version in
[0-9]*.[0-9]*.[0-9]*) ;;
*)
	echo "release.sh: the first word is the version, such as 0.3.0" >&2
	exit 2
	;;
esac
to=${2:-dist/release-$version}
mkdir -p "$(dirname "$to")"
mkdir "$to" # an old one could still have files that this version does not

module=$(go list -m)
for system in linux/amd64 linux/arm64 windows/amd64; do
	os=${system%/*} arch=${system#*/} end=
	[ "$os" != windows ] || end=.exe
	for program in dmc dmc-agent; do
		echo "$program-$os-$arch$end"
		CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-X $module/internal/host.Version=$version" \
			-o "$to/$program-$os-$arch$end" "./cmd/$program"
	done
done
cp LICENSE THIRD_PARTY_LICENSES "$to/"
[ -z "$(git status --porcelain 2>/dev/null)" ] || echo "Note: some changes here are not committed, and these files have them." >&2
cd "$to"
sums=$(sha256sum -- *) # to its end before the file is there: it would be one of those that * finds
printf '%s\n' "$sums" | sed 's/ \*/  /' >SHA256SUMS # Git Bash writes a star before the names
echo "Ready: $(pwd)"
