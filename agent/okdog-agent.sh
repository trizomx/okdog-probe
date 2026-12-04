#!/bin/sh
# Linux lifecycle management for OKDog Agent, following the Nezha V2 service flow.
set -eu
export LC_ALL=C
umask 077

agent_dir=/opt/okdog-agent
script_path=$agent_dir/okdog-agent.sh
command_path=/usr/local/bin/okdog-agent.sh
service=okdog-agent.service
unit_path=/etc/systemd/system/$service
log_path=$agent_dir/okdog-agent.log
log_flag=$agent_dir/log-enabled
asset_base=https://raw.githubusercontent.com/trizomx/okdog-probe/agent-v0.1.2/downloads

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

usage() {
    cat <<'HELP'
用法：okdog-agent.sh [install|start|stop|restart|status|uninstall|toggle-log]
不带参数时打开管理菜单。

安装：okdog-agent.sh install --endpoint URL [--interval 3s]
      [--mount /path] [--interface eth0] [--logs on|off] [--uuid-file PATH]
      [--disable-remote-config]
接入密钥从标准输入读取。磁盘挂载点和网卡参数可以重复指定。
HELP
}

# Write one POSIX shell word to the root-owned launcher without evaluating it.
quote() {
    printf "'"
    printf '%s' "$1" | sed "s/'/'\"'\"'/g"
    printf "'"
}

download() {
    curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
        "$asset_base/$1" -o "$2"
}

check_manager() {
    command -v systemctl >/dev/null 2>&1 && systemctl show-environment >/dev/null 2>&1 ||
        fail 'OKDog Agent 需要正在运行的 systemd。'
}

lock_agent() {
    mkdir -p -- "$agent_dir"
    exec 9>"$agent_dir/.lock"
    flock -x 9
}

install_agent() {
    endpoint=
    interval=3s
    logs=
    identity=
    agent_args=
    while [ "$#" -gt 0 ]; do
        if [ "$1" = --disable-remote-config ]; then
            agent_args="$agent_args --disable-remote-config"
            shift
            continue
        fi
        [ "$#" -ge 2 ] || fail "缺少 $1 的参数。"
        case "$1" in
            --endpoint) endpoint=$2 ;;
            --interval) interval=$2 ;;
            --logs) logs=$2 ;;
            --uuid-file) identity=$2 ;;
            --mount|--interface)
                case "$1:$2" in
                    --mount:/*|--interface:?*) ;;
                    *) fail "$1 的参数无效。" ;;
                esac
                agent_args="$agent_args $1 $(quote "$2")"
                ;;
            *) fail "未知安装参数 $1" ;;
        esac
        shift 2
    done

    case "$endpoint" in
        *[[:space:]]*|*'#'*) fail '上报地址无效。' ;;
    esac
    authority=$(printf '%s\n' "$endpoint" | sed 's|^[^:]*://||; s|[/?].*$||')
    case "$authority" in
        ''|*@*) fail '上报地址无效。' ;;
    esac
    case "$endpoint" in
        https://*) ;;
        http://*)
            printf '%s\n' "$authority" | grep -Eq '^(localhost|127(\.[0-9]{1,3}){3}|\[::1\])(:[0-9]+)?$' ||
                fail 'HTTP 仅用于本机测试。'
            ;;
        *) fail '请填写 HTTPS 上报地址。' ;;
    esac
    case "$interval" in
        *s) seconds=$(printf '%s' "$interval" | sed 's/s$//') ;;
        *) fail '上报间隔请使用秒，例如 3s。' ;;
    esac
    case "$seconds" in
        ''|*[!0-9]*) fail '上报间隔请使用正整数秒。' ;;
    esac
    [ "$seconds" -ge 1 ] && [ "$seconds" -le 9223372036 ] ||
        fail '上报间隔超出可用范围。'
    case "$logs" in
        ''|on|off) ;;
        *) fail '日志参数请使用 on 或 off。' ;;
    esac

    token=
    if [ -t 0 ]; then
        printf '接入密钥：' >&2
        terminal=$(stty -g)
        trap 'stty "$terminal"' 0
        trap 'exit 1' HUP INT TERM
        stty -echo
        IFS= read -r token || :
        stty "$terminal"
        trap - 0 HUP INT TERM
        printf '\n' >&2
    else
        IFS= read -r token || :
    fi
    case "$token" in
        ''|*[![:graph:]]*) fail '接入密钥无效。' ;;
    esac
    [ "${#token}" -le 512 ] || fail '接入密钥无效。'

    case "$(uname -s)/$(uname -m)" in
        Linux/x86_64|Linux/amd64) arch=amd64 ;;
        Linux/aarch64|Linux/arm64) arch=arm64 ;;
        *) fail 'OKDog Agent 支持 Linux AMD64 和 ARM64。' ;;
    esac

    lock_agent
    staging=$(mktemp -d "$agent_dir/.install.XXXXXX")
    trap 'rm -rf -- "$staging"' 0
    trap 'exit 1' HUP INT TERM
    asset=okdog-agent-linux-$arch
    download "$asset" "$staging/$asset"
    download SHA256SUMS "$staging/SHA256SUMS"
    awk -v asset="$asset" '$2 == asset { print $1 "  " asset; count++ } END { exit count != 1 }' \
        "$staging/SHA256SUMS" > "$staging/checksum" || fail '未找到 Agent 校验值。'
    (cd "$staging" && sha256sum --check --status checksum) || fail 'Agent 校验失败。'

    # A migration can import a foreground Agent UUID. Reinstalls preserve the managed UUID.
    if [ -n "$identity" ] && [ ! -f "$agent_dir/uuid" ]; then
        uuid=$(cat -- "$identity")
        printf '%s\n' "$uuid" | grep -Eq '^[[:xdigit:]]{8}(-[[:xdigit:]]{4}){3}-[[:xdigit:]]{12}$' ||
            fail 'Agent UUID 文件无效。'
        printf '%s\n' "$uuid" > "$staging/uuid"
    fi
    {
        printf '%s\n' '#!/bin/sh' 'set -eu'
        printf "if [ -f %s ]; then exec >>%s 2>&1; else exec >/dev/null 2>&1; fi\n" \
            "$(quote "$log_flag")" "$(quote "$log_path")"
        printf 'export OKDOG_AGENT_TOKEN=%s\n' "$(quote "$token")"
        printf 'exec %s --endpoint %s --uuid-file %s --interval %s%s\n' \
            "$(quote "$agent_dir/okdog-agent")" "$(quote "$endpoint")" \
            "$(quote "$agent_dir/uuid")" "$(quote "$interval")" "$agent_args"
    } > "$staging/run"
    chmod 700 "$staging/run" "$staging/$asset"
    unit_tmp=$(mktemp "$unit_path.XXXXXX")
    trap 'rm -rf -- "$staging"; rm -f -- "$unit_tmp"' 0
    cat > "$unit_tmp" <<UNIT
[Unit]
Description=OKDog Agent
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
ExecStart=$agent_dir/run
Restart=always
RestartSec=3s
UMask=0077
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
UNIT
    chmod 644 "$unit_tmp"

    if { [ -e "$command_path" ] || [ -L "$command_path" ]; } &&
        [ "$(readlink "$command_path" || :)" != "$script_path" ]; then
        fail "$command_path 已存在，请移开该文件后再安装。"
    fi
    install -m 755 -- "$(readlink -f "$0")" "$staging/okdog-agent.sh"
    mv -f -- "$staging/okdog-agent.sh" "$script_path"
    mv -f -- "$staging/run" "$agent_dir/run"
    mv -f -- "$staging/$asset" "$agent_dir/okdog-agent"
    if [ -f "$staging/uuid" ]; then
        mv -f -- "$staging/uuid" "$agent_dir/uuid"
    fi
    case "$logs" in
        on) touch -- "$log_flag" ;;
        off) rm -f -- "$log_flag" ;;
    esac
    mv -f -- "$unit_tmp" "$unit_path"
    systemctl daemon-reload
    systemctl enable "$service"
    systemctl restart "$service"
    if [ ! -L "$command_path" ]; then
        ln -s "$script_path" "$command_path"
    fi
    printf '已安装 %s。运行 %s 打开管理菜单。\n' "$service" "$command_path"
}

require_installed() {
    [ -f "$unit_path" ] || fail 'OKDog Agent 尚未安装。'
}

toggle_log() {
    lock_agent
    require_installed
    if [ -f "$log_flag" ]; then
        rm -f -- "$log_flag"
        log_message='日志已关闭'
    else
        touch -- "$log_flag"
        log_message="日志已启用，文件位于 $log_path"
    fi
    if systemctl is-active --quiet "$service"; then
        systemctl restart "$service"
    fi
    printf '%s\n' "$log_message"
}

uninstall_agent() {
    lock_agent
    if [ -f "$unit_path" ]; then
        systemctl disable --now "$service"
        rm -f -- "$unit_path"
        systemctl daemon-reload
    fi
    if [ "$(readlink "$command_path" || :)" = "$script_path" ]; then
        rm -f -- "$command_path"
    fi
    rm -f -- "$agent_dir/okdog-agent" "$agent_dir/run" "$script_path" "$log_flag" \
        "$agent_dir/uuid.policy.json" "$agent_dir/uuid.policy.json.lock"
    printf '已卸载 %s。保留节点 UUID 和已有日志供重装或排查使用。\n' "$service"
}

menu() {
    while :; do
        log_label=启用日志
        if [ -f "$log_flag" ]; then
            log_label=关闭日志
        fi
        printf '\n%s\n' 'OKDog Agent 管理' '1. 安装' '2. 查看状态' '3. 启动' \
            '4. 停止' '5. 重启' '6. 卸载' "7. $log_label" '0. 退出'
        printf '选择操作：'
        IFS= read -r choice || return 0
        case "$choice" in
            1)
                printf '上报地址：'
                IFS= read -r endpoint || return 0
                printf '上报间隔 [3s]：'
                IFS= read -r interval || return 0
                sh "$0" install --endpoint "$endpoint" --interval "${interval:-3s}" || :
                ;;
            2) systemctl --no-pager status "$service" || : ;;
            3) sh "$0" start || : ;;
            4) sh "$0" stop || : ;;
            5) sh "$0" restart || : ;;
            6)
                printf '确认卸载 [y/N]：'
                IFS= read -r confirm || return 0
                case "$confirm" in
                    y|Y) sh "$0" uninstall && return 0 ;;
                esac
                ;;
            7) sh "$0" toggle-log || : ;;
            0) return 0 ;;
            *) printf '%s\n' '请选择菜单中的编号。' ;;
        esac
    done
}

action=${1:-menu}
if [ "$#" -gt 0 ]; then
    shift
fi
case "$action" in
    -h|--help|help) usage; exit 0 ;;
    menu|install|uninstall|start|stop|restart|status|toggle-log) ;;
    *) usage >&2; exit 1 ;;
esac
if [ "$action" != install ] && [ "$#" -gt 0 ]; then
    fail '此操作无需参数。'
fi

check_manager
if [ "$action" != status ] && [ "$action" != menu ] && [ "$(id -u)" -ne 0 ]; then
    command -v sudo >/dev/null 2>&1 || fail '请以 root 权限执行此操作。'
    exec sudo -- sh "$0" "$action" "$@"
fi
case "$action" in
    menu) menu ;;
    install) install_agent "$@" ;;
    uninstall) uninstall_agent ;;
    start|stop|restart) lock_agent; require_installed; systemctl "$action" "$service" ;;
    status) systemctl --no-pager status "$service" ;;
    toggle-log) toggle_log ;;
esac
