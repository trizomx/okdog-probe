#!/bin/sh
set -eu

if [ "$(uname -s)" != Linux ]; then
    printf '%s\n' 'OKDog Agent requires Linux.' >&2
    exit 1
fi

# Same uname aliases as the Nezha Agent installer, limited to published builds.
case "$(uname -m)" in
    amd64|x86_64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *)
        printf '%s\n' 'OKDog Agent supports Linux AMD64 and ARM64.' >&2
        exit 1
        ;;
esac

if [ "$#" -eq 0 ] || [ -z "${OKDOG_AGENT_TOKEN:-}" ]; then
    printf '%s\n' 'Set OKDOG_AGENT_TOKEN and pass the report URL as the first argument.' >&2
    exit 1
fi
endpoint=$1
shift

binary=./okdog-agent
if [ -d "$binary" ]; then
    printf '%s\n' 'The path ./okdog-agent is a directory.' >&2
    exit 1
fi
download_dir=$(mktemp -d './.okdog-agent.XXXXXX')
trap 'rm -rf -- "$download_dir"' 0
trap 'exit 1' HUP INT TERM

asset_base=https://raw.githubusercontent.com/trizomx/okdog-probe/agent-v0.1.2/downloads
asset=okdog-agent-linux-$arch
curl --fail --location --proto '=https' --proto-redir '=https' \
    "$asset_base/$asset" -o "$download_dir/okdog-agent"
curl --fail --location --proto '=https' --proto-redir '=https' \
    "$asset_base/SHA256SUMS" -o "$download_dir/SHA256SUMS"
awk -v asset="$asset" '$2 == asset { print $1 "  okdog-agent"; count++ } END { exit count != 1 }' \
    "$download_dir/SHA256SUMS" > "$download_dir/checksum"
(cd "$download_dir" && sha256sum -c checksum >/dev/null)
chmod +x "$download_dir/okdog-agent"
mv -f -- "$download_dir/okdog-agent" "$binary"
rm -rf -- "$download_dir"
exec "$binary" --endpoint "$endpoint" "$@"
