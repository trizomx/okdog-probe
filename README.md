# OKDog Agent

OKDog Agent collects Linux host metrics and sends them to the OKDog Probe plugin for Halo. In okdog-dash, open **节点 → 安装命令** and copy the generated command to the target server. The installer detects AMD64 or ARM64, verifies the binary, and enables the `okdog-agent.service` systemd unit.

Run `okdog-agent.sh` on the server to open the management menu. The same menu entry enables or disables file logging. When enabled, the Agent appends to `/opt/okdog-agent/okdog-agent.log`. Check the service with `systemctl status okdog-agent.service`.

The Agent uses the enrollment secret and a locally persisted UUID. The command from an existing node's installation button includes that node's UUID. A new node uses UUIDv7, with millisecond time and cryptographic randomness. The installer accepts `--uuid` and preserves an existing local identity if the supplied UUID differs. Use the original node's installation button when reinstalling. The default report interval is 3 seconds. On Linux systems without a supported service manager, use the checksum-verifying `agent/install.sh` or run the binary in the foreground. The `--once` option sends one sample and exits. Use `--help` to see additional options.

Collection policy is received in the authenticated report response. The Agent validates the allowed metrics and a remote report interval of 1–60 seconds. It saves the policy locally before acknowledging the version, so a restart can resume it. Set `--disable-remote-config` locally to use only local settings.

Minimal Alpine installations can install prerequisites with `apk add curl ca-certificates flock`. Runit detection also uses `pgrep`.

Build from source using the Go version in `agent/go.mod` with `cd agent && go build -o okdog-agent .`.
