#!/bin/sh
# Linux lifecycle management for OKDog Agent, following the Nezha V2 service flow.
set -eu
export LC_ALL=C
umask 077

agent_dir=/opt/okdog-agent
script_path=$agent_dir/okdog-agent.sh
command_path=/usr/local/bin/okdog-agent.sh
service_name=okdog-agent
log_path=$agent_dir/okdog-agent.log
log_flag=$agent_dir/log-enabled
asset_base=https://raw.githubusercontent.com/trizomx/okdog-probe/agent-v0.1.4/downloads

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

usage() {
    cat <<'HELP'
用法：okdog-agent.sh [install|start|stop|restart|status|update|uninstall|toggle-log]
不带参数时打开管理菜单。

安装：okdog-agent.sh install --endpoint URL [--interval 3s]
      [--mount /path] [--interface eth0] [--logs on|off] [--uuid UUID] [--uuid-file PATH]
      [--disable-remote-config]
接入密钥从标准输入读取。磁盘挂载点和网卡参数可以重复指定。
支持 systemd、OpenRC 和 runit，安装脚本会自动识别。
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

detect_manager() {
    service=$service_name
    if command -v systemctl >/dev/null 2>&1 && systemctl show-environment >/dev/null 2>&1; then
        manager=systemd
        service=$service_name.service
        unit_path=/etc/systemd/system/$service
        return
    fi
    if command -v rc-service >/dev/null 2>&1 && command -v rc-update >/dev/null 2>&1 &&
        command -v supervise-daemon >/dev/null 2>&1 &&
        [ -f /run/openrc/softlevel ]; then
        manager=openrc
        unit_path=/etc/init.d/$service
        return
    fi
    if command -v sv >/dev/null 2>&1 && command -v pgrep >/dev/null 2>&1 &&
        pgrep -x runsvdir >/dev/null 2>&1; then
        for service_root in /var/service /run/runit/service /etc/service; do
            if [ -d "$service_root" ]; then
                manager=runit
                runit_dir=/etc/sv/$service
                runit_link=$service_root/$service
                unit_path=$runit_dir/run
                return
            fi
        done
    fi
    fail '未找到正在运行的 systemd、OpenRC 或 runit。可使用 install.sh 在前台运行 Agent。'
}

service_action() (
    # OpenRC starts a supervisor from this process. Keep the install lock in the caller.
    exec 9>&-
    case "$manager:$1" in
        systemd:status) systemctl --no-pager status "$service" ;;
        systemd:*) systemctl "$1" "$service" ;;
        openrc:*) rc-service "$service" "$1" ;;
        runit:start) sv -w 15 up "$runit_link" ;;
        runit:stop) sv -w 15 down "$runit_link" ;;
        runit:restart) sv -w 15 down "$runit_link" && sv -w 15 up "$runit_link" ;;
        runit:status) sv status "$runit_link" ;;
    esac
)

service_running() {
    case "$manager" in
        systemd) systemctl is-active --quiet "$service" ;;
        openrc) rc-service --quiet "$service" status >/dev/null 2>&1 ;;
        runit) sv status "$runit_link" 2>/dev/null | grep -q '^run:' ;;
    esac
}

openrc_autostart() {
    rc-update show default | awk -v name="$service" '$1 == name { found=1 } END { exit !found }'
}

write_service_unit() {
    case "$manager" in
        systemd)
            cat <<UNIT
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
            ;;
        openrc)
            cat <<UNIT
#!/sbin/openrc-run
description="OKDog Agent"
command="$agent_dir/run"
supervisor="supervise-daemon"
respawn_delay=3
respawn_max=0

depend() {
    use net
}
UNIT
            ;;
        runit)
            printf '%s\n' '#!/bin/sh' "exec $agent_dir/run"
            ;;
    esac
}

enable_service() {
    case "$manager" in
        systemd)
            systemctl daemon-reload
            systemctl enable "$service"
            ;;
        openrc)
            if ! openrc_autostart; then
                rc-update add "$service" default
            fi
            ;;
        runit)
            new_link=false
            if [ ! -L "$runit_link" ]; then
                ln -s "$runit_dir" "$runit_link"
                new_link=true
            fi
            attempts=0
            until sv status "$runit_link" >/dev/null 2>&1; do
                attempts=$((attempts + 1))
                [ "$attempts" -lt 15 ] || fail '等待 runit 加载服务超时。'
                sleep 1
            done
            if [ "$new_link" = true ]; then
                service_action start
                return
            fi
            ;;
    esac
    if service_running; then
        service_action restart
    else
        service_action start
    fi
}

remove_service_unit() {
    [ -f "$unit_path" ] || return 0
    case "$manager" in
        systemd)
            systemctl disable --now "$service"
            rm -f -- "$unit_path"
            systemctl daemon-reload
            ;;
        openrc)
            service_action stop
            if openrc_autostart; then
                rc-update del "$service" default
            fi
            rm -f -- "$unit_path"
            ;;
        runit)
            if [ -L "$runit_link" ]; then
                [ "$(readlink "$runit_link")" = "$runit_dir" ] || fail "$runit_link 指向其他服务。"
                service_action stop
                rm -f -- "$runit_link"
            fi
            if sv status "$runit_dir" >/dev/null 2>&1; then
                sv -w 15 exit "$runit_dir"
            fi
            rm -f -- "$unit_path"
            rm -rf -- "$runit_dir/supervise"
            rmdir -- "$runit_dir" 2>/dev/null || :
            ;;
    esac
}

lock_agent() {
    command -v flock >/dev/null 2>&1 || fail '需要 flock。请安装发行版提供的 flock 或 util-linux。'
    mkdir -p -- "$agent_dir"
    exec 9>"$agent_dir/.lock"
    flock -x 9
}

normalize_uuid() {
    [ "$#" -eq 1 ] && [ "${#1}" -eq 36 ] &&
        printf '%s\n' "$1" | grep -Eq '^[[:xdigit:]]{8}(-[[:xdigit:]]{4}){3}-[[:xdigit:]]{12}$' ||
        return 1
    printf '%s' "$1" | tr 'A-F' 'a-f'
}

read_uuid() {
    [ -f "$1" ] || return 1
    value=$(sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' -e '/^$/d' < "$1") || return 1
    normalize_uuid "$value"
}

check_existing_uuid() {
    local_uuid=$(read_uuid "$agent_dir/uuid") || fail '本机 Agent UUID 文件无效。'
    if [ -n "$requested_uuid" ] && [ "$local_uuid" != "$requested_uuid" ]; then
        fail "本机已登记 UUID $local_uuid，请使用该节点的安装命令。"
    fi
}

install_agent() {
    command -v curl >/dev/null 2>&1 || fail '安装需要 curl 和系统 CA 证书。'
    endpoint=
    interval=3s
    logs=
    identity=
    requested_uuid=
    local_uuid=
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
            --uuid) requested_uuid=$(normalize_uuid "$2") || fail '请填写有效的 Agent UUID。' ;;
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
    if [ -n "$identity" ]; then
        imported_uuid=$(read_uuid "$identity") || fail '指定的 Agent UUID 文件无效。'
        if [ -n "$requested_uuid" ] && [ "$requested_uuid" != "$imported_uuid" ]; then
            fail '指定的 UUID 与 UUID 文件内容不一致。'
        fi
        requested_uuid=$imported_uuid
    fi
    if [ -e "$agent_dir/uuid" ] || [ -L "$agent_dir/uuid" ]; then
        check_existing_uuid
    fi
    if [ "$manager" = runit ]; then
        if { [ -e "$runit_link" ] || [ -L "$runit_link" ]; } &&
            [ "$(readlink "$runit_link" || :)" != "$runit_dir" ]; then
            fail "$runit_link 已被其他服务占用。"
        fi
        mkdir -p -m 755 -- "$runit_dir"
    fi
    staging=$(mktemp -d "$agent_dir/.install.XXXXXX")
    trap 'rm -rf -- "$staging"' 0
    trap 'exit 1' HUP INT TERM
    asset=okdog-agent-linux-$arch
    download "$asset" "$staging/$asset"
    download SHA256SUMS "$staging/SHA256SUMS"
    awk -v asset="$asset" '$2 == asset { print $1 "  " asset; count++ } END { exit count != 1 }' \
        "$staging/SHA256SUMS" > "$staging/checksum" || fail '未找到 Agent 校验值。'
    (cd "$staging" && sha256sum -c checksum >/dev/null) || fail 'Agent 校验失败。'

    {
        printf '%s\n' '#!/bin/sh' 'set -eu'
        printf "if [ -f %s ]; then exec >>%s 2>&1; else exec >/dev/null 2>&1; fi\n" \
            "$(quote "$log_flag")" "$(quote "$log_path")"
        printf 'export OKDOG_AGENT_TOKEN=%s\n' "$(quote "$token")"
        printf 'exec %s --managed-updates --endpoint %s --uuid-file %s --interval %s%s\n' \
            "$(quote "$agent_dir/okdog-agent")" "$(quote "$endpoint")" \
            "$(quote "$agent_dir/uuid")" "$(quote "$interval")" "$agent_args"
    } > "$staging/run"
    chmod 700 "$staging/run" "$staging/$asset"
    unit_tmp=$(mktemp "$unit_path.XXXXXX")
    trap 'rm -rf -- "$staging"; rm -f -- "$unit_tmp"' 0
    write_service_unit > "$unit_tmp"
    if [ "$manager" = systemd ]; then
        chmod 644 "$unit_tmp"
    else
        chmod 755 "$unit_tmp"
    fi

    if { [ -e "$command_path" ] || [ -L "$command_path" ]; } &&
        [ "$(readlink "$command_path" || :)" != "$script_path" ]; then
        fail "$command_path 已存在，请移开该文件后再安装。"
    fi
    install -m 755 -- "$(readlink -f "$0")" "$staging/okdog-agent.sh"
    if [ -n "$requested_uuid" ] && [ -z "$local_uuid" ]; then
        printf '%s\n' "$requested_uuid" > "$staging/uuid"
        # A concurrent Agent can create this file. Accept the same identity and preserve any other.
        if ! ln -T -- "$staging/uuid" "$agent_dir/uuid" 2>/dev/null; then
            check_existing_uuid
        fi
    fi
    mv -f -- "$staging/okdog-agent.sh" "$script_path"
    mv -f -- "$staging/run" "$agent_dir/run"
    mv -f -- "$staging/$asset" "$agent_dir/okdog-agent"
    case "$logs" in
        on) touch -- "$log_flag" ;;
        off) rm -f -- "$log_flag" ;;
    esac
    mv -f -- "$unit_tmp" "$unit_path"
    enable_service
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
    if service_running; then
        service_action restart
    fi
    printf '%s\n' "$log_message"
}

update_agent() {
    lock_agent
    require_installed
    status=0
    "$agent_dir/okdog-agent" --update || status=$?
    case "$status" in
        0) ;;
        42)
            if service_running; then
                service_action restart
            fi
            ;;
        *) return "$status" ;;
    esac
}

uninstall_agent() {
    lock_agent
    remove_service_unit
    if [ "$(readlink "$command_path" || :)" = "$script_path" ]; then
        rm -f -- "$command_path"
    fi
    rm -f -- "$agent_dir/okdog-agent" "$agent_dir/run" "$script_path" "$log_flag" \
        "$agent_dir/uuid.policy.json" "$agent_dir/uuid.policy.json.lock" "$agent_dir/uuid.policy.json.update"
    printf '已卸载 %s。保留节点 UUID 和已有日志供重装或排查使用。\n' "$service"
}

menu() {
    while :; do
        log_label=启用日志
        if [ -f "$log_flag" ]; then
            log_label=关闭日志
        fi
        printf '%s\n' 'OKDog Agent 管理' '1. 安装' '2. 查看状态' '3. 启动' \
            '4. 停止' '5. 重启' '6. 卸载' "7. $log_label" '8. 更新 Agent' '0. 退出'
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
            2) service_action status || : ;;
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
            8) sh "$0" update || : ;;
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
    menu|install|uninstall|start|stop|restart|status|toggle-log|update) ;;
    *) usage >&2; exit 1 ;;
esac
if [ "$action" != install ] && [ "$#" -gt 0 ]; then
    fail '此操作无需参数。'
fi

if [ "$action" != status ] && [ "$(id -u)" -ne 0 ]; then
    if command -v sudo >/dev/null 2>&1; then
        exec sudo -- sh "$0" "$action" "$@"
    fi
    if command -v doas >/dev/null 2>&1; then
        exec doas sh "$0" "$action" "$@"
    fi
    fail '请以 root 权限执行此操作。'
fi
detect_manager
case "$action" in
    menu) menu ;;
    install) install_agent "$@" ;;
    uninstall) uninstall_agent ;;
    start|stop|restart) lock_agent; require_installed; service_action "$action" ;;
    status) require_installed; service_action status ;;
    toggle-log) toggle_log ;;
    update) update_agent ;;
esac
