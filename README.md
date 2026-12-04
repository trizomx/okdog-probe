# OKDog Agent

OKDog Agent collects Linux host metrics and sends them to the OKDog Probe plugin for Halo. In okdog-dash, open **节点 → 安装命令** to generate a command for your server architecture and site.

The Agent uses the configured enrollment secret and a locally persisted UUID. It runs in the foreground by default. The `--once` option sends one sample and exits. Use `--help` to see additional options.

Released binaries target Linux AMD64 and ARM64. Build from source using the Go version in `agent/go.mod` with `cd agent && go build -o okdog-agent .`.
