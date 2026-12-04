# OKDog Agent

OKDog Agent collects Linux host metrics and sends them to the OKDog Probe plugin for Halo. In okdog-dash, open **节点 → 安装命令** and copy the generated command to the target server. The installer detects AMD64 or ARM64, verifies the binary, and starts the Agent under systemd, OpenRC, or runit. With systemd the unit is `okdog-agent.service`.

Run `okdog-agent.sh` on the server to open the management menu. The same menu entry enables or disables file logging. When enabled, the Agent appends to `/opt/okdog-agent/okdog-agent.log`. Check the service with `systemctl status okdog-agent.service`.

The Agent uses the enrollment secret and a locally persisted UUID. The command from an existing node's installation button includes that node's UUID. A new node uses UUIDv7, with millisecond time and cryptographic randomness. The installer accepts `--uuid` and preserves an existing local identity if the supplied UUID differs. Use the original node's installation button when reinstalling. The default report interval is 3 seconds. On Linux systems without a supported service manager, use the checksum-verifying `agent/install.sh` or run the binary in the foreground. The `--once` option sends one sample and exits. Use `--help` to see additional options.

Collection policy is received in the authenticated report response. The Agent validates the allowed metrics and a remote report interval of 1–60 seconds. It saves the policy locally before acknowledging the version, so a restart can resume it. Set `--disable-remote-config` locally to use only local settings.

Use `okdog-agent.sh update` or the management menu to check for a newer official GitHub release. If running, the service restarts after a verified replacement. In okdog-dash, the node policy can enable automatic updates (off by default) or request an update on the next report. A managed Agent reports the result back to the dashboard. Existing nodes can reinstall with the same UUID to gain the updater.

The updater accepts only stable `agent-vX.Y.Z` releases from this repository. It resolves the release tag to a commit, verifies the SHA-256 digest and Linux executable architecture, and swaps the binary atomically. Release checks use public GitHub endpoints independently of report credentials.

Starting in v0.1.5, Linux Agents also report the visible process count, TCP and UDP sockets in use, and any available GPU or temperature metrics. GPU data comes from Linux DRM telemetry or `nvidia-smi`. From v0.1.6, CPU, memory, disk, process count, network and TCP/UDP counts are the six default collectors. Load, swap, uptime, GPU and temperature are opt-in through each node’s collection policy. Older dashboards retain their existing policy controls.

Minimal Alpine installations can install prerequisites with `apk add curl ca-certificates flock`. Runit detection also uses `pgrep`.

Build from source using the Go version in `agent/go.mod` with `cd agent && go build -o okdog-agent .`.
