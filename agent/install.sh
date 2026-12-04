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

asset_base=https://raw.githubusercontent.com/trizomx/okdog-probe/cde5ecfe0317a782fe2bb6b2be1edf9806e08f06/downloads
curl --fail --location --proto '=https' --proto-redir '=https' \
    "$asset_base/okdog-agent-linux-$arch" -o "$download_dir/okdog-agent"
chmod +x "$download_dir/okdog-agent"
mv -f -- "$download_dir/okdog-agent" "$binary"
rmdir -- "$download_dir"
exec "$binary" --endpoint "$endpoint" "$@"
