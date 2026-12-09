#!/bin/bash
# NodePanel v2.1.0 纯 Go 单二进制安装脚本
#
# 零 Python / venv / pip 依赖，128MB 内存小鸡亦可流畅安装与运行。
# 支持从 v1.x（Python 版）平滑原地升级，自动保留现有用户、流量与面板配置。
set -eE
umask 077

# ---------------------------------------------------------------------------
# 品牌与部署路径
# ---------------------------------------------------------------------------
REPO="${IVPN_REPO:-${IVPANEL_REPO:-Enteral11/nodepanel}}"
RELEASE_TAG="${IVPANEL_RELEASE_TAG:-v2.3.1}"
SINGBOX_RELEASE_TAG="${IVPANEL_SINGBOX_TAG:-v1.0.8}"
PRODUCT_NAME="${IVPN_PRODUCT_NAME:-NodePanel}"
CLI_NAME="${IVPN_CLI_NAME:-nodepanel}"
BIN_PATH="/usr/local/bin/${CLI_NAME}"
DATA_DIR="${IVPANEL_DATA_DIR:-/etc/nodepanel}"       # 数据目录，升级不删除
WEB_DATA_DIR="${DATA_DIR}/web"
SERVICE_NAME="${IVPANEL_WEB_SERVICE:-nodepanel-web}"
HELPER_SERVICE_NAME="${IVPANEL_HELPER_SERVICE:-nodepanel-helper}"
UPDATE_SERVICE_NAME="${IVPANEL_UPDATE_SERVICE:-nodepanel-update}"
WEB_USER="${IVPANEL_WEB_USER:-nodepanel-web}"
SB_SERVICE_NAME="sing-box"
SB_USER="${IVPANEL_SB_USER:-nodepanel-sb}"
ACME_STAGE_DIR="${IVPANEL_ACME_DIR:-/etc/nodepanel-acme}"
PANEL_CERT_STORE="${IVPANEL_CERT_STORE:-/etc/nodepanel-cert}"
HELPER_RUN_DIR="${IVPANEL_RUN_DIR:-/run/nodepanel}"
PRODUCT_SLUG="${IVPANEL_SLUG:-nodepanel}"

CERT_DOMAIN="${IVPANEL_CERT_DOMAIN:-${IVPN_CERT_DOMAIN:-}}"
CF_TOKEN="${IVPN_CF_TOKEN:-${IVPANEL_CF_TOKEN:-}}"

ASSET_SINGBOX_VERSION="${IVPANEL_SINGBOX_VERSION:-1.14.2}"
ASSET_SINGBOX_SHA256_AMD64="${IVPN_SINGBOX_SHA256_AMD64:-7015a04bd65be428c710bfaa03eb5f97f7019ab24a8f8f43b4d0aa82713a2987}"
ASSET_SINGBOX_SHA256_ARM64="${IVPN_SINGBOX_SHA256_ARM64:-b43a1fb1bda131c6653576741ce527eb2bdeab7c9308ca90ee8b972abb7e4a7f}"

ACME_VERSION="3.1.4"
ACME_SHA256="e5f8e187bbf5251e0cd8891f2622daab9850366bd17bea9f92c2fe2ee091fd32"

HOME="$(getent passwd 0 2>/dev/null | cut -d: -f6)"
export HOME="${HOME:-/root}"
ACME_HOME="${HOME}/.acme.sh"

TMP_DIR=""
ROLLBACK_DIR=""
ROLLBACK_ARMED="0"
WEB_WAS_ACTIVE="0"
SB_WAS_ACTIVE="0"
HELPER_WAS_ACTIVE="0"
FIREWALL_STATE_SAVED="0"
UFW_EXISTING_RULES=""
FIREWALLD_EXISTING_RULES=""
SB_BIN="/usr/local/bin/sing-box"
SB_STAGED=""
BIN_STAGED=""
RESULT_FILE="${WEB_DATA_DIR}/install-result.env"
RESULT_JSON="${WEB_DATA_DIR}/install-result.json"

PANEL_PORT="2083"
LOGIN_PATH=""
ASSET_PATH=""
LE_ACTIVE=""
IVPN_NAT_MODE="${IVPN_NAT_MODE:-${IVPANEL_NAT_MODE:-0}}"
IVPN_PANEL_PORT="${IVPN_PANEL_PORT:-${IVPANEL_PANEL_PORT:-}}"
IVPN_LISTEN_PORT="${IVPN_LISTEN_PORT:-${IVPANEL_LISTEN_PORT:-}}"
IVPN_PUBLIC_PORT="${IVPN_PUBLIC_PORT:-${IVPANEL_PUBLIC_PORT:-}}"
ADMIN_PASS=""
ADMIN_USER="admin"
FRESH_INSTALL="1"
ACME_CONF=""

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; CYAN='\033[0;36m'; NC='\033[0m'
echo_line(){ echo -e "${CYAN}============================================================${NC}"; }
IVPN_DIED=0
die(){ IVPN_DIED=1; echo -e "${RED}错误：$1${NC}" >&2; exit 1; }

IVPN_FAIL_LINE=0
on_unexpected_exit(){
  local code=$?
  if [[ "$code" != "0" && "$ROLLBACK_ARMED" == "1" ]]; then
    rollback_install || true
  fi
  cleanup_tmp || true
  [[ "$IVPN_DIED" == "1" || "$code" == "0" ]] && return
  echo "" >&2
  echo -e "${RED}安装没有完成（第 ${IVPN_FAIL_LINE} 行意外中断，退出码 ${code}）。${NC}" >&2
  echo -e "${YELLOW}你的数据没有丢失。直接重新运行一次同样的安装命令即可，脚本会接着装。${NC}" >&2
}
trap 'IVPN_FAIL_LINE=$LINENO' ERR
trap on_unexpected_exit EXIT

verify_sha256(){
  local file="$1" expected="$2" actual
  [[ "$expected" =~ ^[0-9a-fA-F]{64}$ ]] || die "安装包缺少经过审核的 SHA-256 摘要。"
  actual="$(sha256sum "$file" | awk '{print $1}')"
  [[ "${actual,,}" == "${expected,,}" ]] || die "安装包 SHA-256 校验失败（期望 ${expected}，实际 ${actual}），已停止安装。"
}

init_private_tmp(){
  mkdir -p /var/tmp
  TMP_DIR="$(mktemp -d /var/tmp/${CLI_NAME}-install.XXXXXX)" || die "无法创建安全临时目录。"
  [[ -d "$TMP_DIR" && ! -L "$TMP_DIR" && "$(stat -c %u "$TMP_DIR")" == "0" ]] \
    || die "临时目录所有权异常。"
  ROLLBACK_DIR="${TMP_DIR}/rollback"
  mkdir -p "$ROLLBACK_DIR"
}

cleanup_tmp(){
  if [[ -n "${TMP_DIR:-}" && "$TMP_DIR" == /var/tmp/${CLI_NAME}-install.* \
        && -d "$TMP_DIR" && ! -L "$TMP_DIR" ]]; then
    rm -rf -- "$TMP_DIR"
  fi
}

check_root(){ [[ "$EUID" -eq 0 ]] || die "请用 root 用户运行这个脚本。"; }
validate_repo(){
  [[ "$REPO" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$ ]] \
    || die "GitHub 仓库必须写成 owner/repo。"
}

detect_arch(){
  case "$(uname -m)" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *) die "暂不支持这个 CPU 架构：$(uname -m)。请使用 x86_64 或 ARM64 服务器。" ;;
  esac
}

gen_secret(){
  openssl rand -base64 $(( $1 * 2 )) | tr -dc 'a-zA-Z0-9' | head -c "$1"
}

port_in_use(){ ss -lntu 2>/dev/null | awk '{print $5}' | grep -Eq "[:.]${1}$"; }

random_port(){
  local avoid="${1:-}" port i
  for i in $(seq 1 20); do
    port="$(shuf -i 20000-60000 -n 1)"
    [[ "$port" == "$avoid" ]] && continue
    port_in_use "$port" && continue
    echo "$port"
    return 0
  done
  die "找不到可用的管理页面端口，请稍后再运行一次安装命令。"
}

APT_WAIT_LIMIT=900
UU_RUNNING_RE='/unattended-upgrade( |$)'
wait_for_apt(){
  command -v pgrep >/dev/null 2>&1 || return 0
  local waited=0
  while pgrep -x 'apt|apt-get|dpkg' >/dev/null 2>&1 || pgrep -f "$UU_RUNNING_RE" >/dev/null 2>&1; do
    (( waited == 0 )) && echo -e "${YELLOW}系统正在后台自动更新，等它完成后继续...${NC}"
    (( waited >= APT_WAIT_LIMIT )) && die "系统自动更新超过 15 分钟仍未结束。请稍后重新运行安装命令。"
    sleep 10
    waited=$((waited + 10))
  done
  return 0
}

install_dependencies(){
  echo -e "${YELLOW}正在安装轻量级系统依赖（无需 Python / pip）...${NC}"
  if command -v apt-get >/dev/null 2>&1; then
    wait_for_apt
    local apt=(apt-get -o DPkg::Lock::Timeout=300)
    "${apt[@]}" update -y || echo -e "${YELLOW}提示：部分软件源更新失败，继续尝试安装所需软件包。${NC}"
    DEBIAN_FRONTEND=noninteractive "${apt[@]}" install -y \
      curl jq openssl iproute2 tar ca-certificates socat
    command -v qrencode >/dev/null 2>&1 \
      || DEBIAN_FRONTEND=noninteractive "${apt[@]}" install -y qrencode >/dev/null 2>&1 \
      || true
  elif command -v dnf >/dev/null 2>&1; then
    dnf install -y jq openssl iproute tar ca-certificates socat
    if ! command -v curl >/dev/null 2>&1; then
      dnf install -y curl-minimal || dnf install -y curl
    fi
    command -v qrencode >/dev/null 2>&1 \
      || dnf install -y qrencode >/dev/null 2>&1 \
      || true
  else
    die "暂不支持当前系统的软件包管理器；需要 apt-get 或 dnf。"
  fi
}

check_dependencies_ready(){
  echo -e "${YELLOW}正在检测运行环境...${NC}"
  local missing=()
  for cmd in curl jq openssl ss tar socat systemctl sha256sum; do
    command -v "$cmd" >/dev/null 2>&1 || missing+=("$cmd")
  done
  [[ "${#missing[@]}" -gt 0 ]] && die "缺少必要命令：${missing[*]}。"
  [[ -d /run/systemd/system ]] || die "当前系统未运行 systemd，无法安装管理服务。"
}

download_nodepanel_binary(){
  local arch asset sums_file expected url
  arch="$(detect_arch)"
  asset="nodepanel-linux-${arch}"
  BIN_STAGED="${TMP_DIR}/${asset}"

  if [[ -n "${IVPN_BINARY_PATH:-}" && -s "${IVPN_BINARY_PATH}" ]]; then
    echo -e "${YELLOW}使用本地指定的 NodePanel 二进制...${NC}"
    install -m 755 "$IVPN_BINARY_PATH" "$BIN_STAGED"
  else
    echo -e "${YELLOW}正在从 GitHub Release (${RELEASE_TAG}) 下载 ${asset}...${NC}"
    sums_file="${TMP_DIR}/SHA256SUMS.txt"
    url="https://github.com/${REPO}/releases/download/${RELEASE_TAG}/${asset}"
    curl -fsSL --connect-timeout 15 --retry 3 -o "$sums_file" \
      "https://github.com/${REPO}/releases/download/${RELEASE_TAG}/SHA256SUMS.txt" \
      || die "下载 SHA256SUMS.txt 失败。请确认服务器可访问 GitHub 且 Release ${RELEASE_TAG} 已发布。"
    expected="$(awk -v target="$asset" '{gsub(/^\*/, "", $2); if ($2 == target) {print $1; exit}}' "$sums_file")"
    [[ -n "$expected" ]] || die "SHA256SUMS.txt 中未找到 ${asset} 的校验记录。"
    curl -fsSL --connect-timeout 15 --retry 3 -o "$BIN_STAGED" "$url" \
      || die "下载 ${asset} 失败。"
    verify_sha256 "$BIN_STAGED" "$expected"
    chmod 755 "$BIN_STAGED"
  fi

  "$BIN_STAGED" version >/dev/null 2>&1 || die "下载到的 NodePanel 二进制无法在当前架构运行。"
  echo -e "${GREEN}NodePanel 二进制校验通过：$("$BIN_STAGED" version)${NC}"
}

has_stats_support(){ "$1" version 2>/dev/null | grep -q with_v2ray_api; }
singbox_version(){ "$1" version 2>/dev/null | awk 'NR==1 {sub(/^v/, "", $3); print $3}'; }

install_singbox_core(){
  local arch sb_ver url expected archive extracted
  SB_STAGED=""
  if [[ -x "$SB_BIN" ]] && has_stats_support "$SB_BIN" \
     && [[ "$(singbox_version "$SB_BIN")" == "$ASSET_SINGBOX_VERSION" ]]; then
    echo -e "${GREEN}已安装 sing-box：$($SB_BIN version | head -n 1)${NC}"
    return
  fi
  echo -e "${YELLOW}正在下载并校验 sing-box v${ASSET_SINGBOX_VERSION}...${NC}"
  arch="$(detect_arch)"
  sb_ver="$ASSET_SINGBOX_VERSION"
  SB_STAGED="${TMP_DIR}/sing-box.new"
  if [[ -n "${IVPN_SINGBOX_BIN_PATH:-}" && -s "${IVPN_SINGBOX_BIN_PATH}" ]]; then
    expected="${IVPN_SINGBOX_SHA256:-}"
    verify_sha256 "$IVPN_SINGBOX_BIN_PATH" "$expected"
    install -m 755 "$IVPN_SINGBOX_BIN_PATH" "$SB_STAGED"
  else
    case "$arch" in
      amd64) expected="${IVPN_SINGBOX_SHA256_AMD64:-$ASSET_SINGBOX_SHA256_AMD64}" ;;
      arm64) expected="${IVPN_SINGBOX_SHA256_ARM64:-$ASSET_SINGBOX_SHA256_ARM64}" ;;
    esac
    url="https://github.com/${REPO}/releases/download/${SINGBOX_RELEASE_TAG}/sing-box-${sb_ver}-linux-${arch}.tar.gz"
    archive="${TMP_DIR}/sing-box.tar.gz"
    curl -fsSL --connect-timeout 15 --retry 3 -o "$archive" "$url" \
      || die "下载 sing-box 失败。请确认这台服务器能访问 GitHub。"
    verify_sha256 "$archive" "$expected"
    mkdir -p "${TMP_DIR}/sing-box-extract"
    tar -xzf "$archive" -C "${TMP_DIR}/sing-box-extract" \
      --no-same-owner --no-same-permissions || die "解压 sing-box 失败。"
    extracted="${TMP_DIR}/sing-box-extract/sing-box-${sb_ver}-linux-${arch}/sing-box"
    [[ -f "$extracted" && ! -L "$extracted" ]] || die "sing-box 安装包结构不正确。"
    install -m 755 "$extracted" "$SB_STAGED"
  fi
  has_stats_support "$SB_STAGED" || die "下载到的 sing-box 不含流量统计支持，安装中止。"
  echo -e "${GREEN}sing-box 校验完成：v${sb_ver}${NC}"
}

check_existing_install(){
  local known="0" unit
  if [[ -f "${WEB_DATA_DIR}/settings.json" || -f "${WEB_DATA_DIR}/panel.db" ]]; then
    known="1"
  fi
  if [[ "$known" != "1" ]]; then
    for unit in "/etc/systemd/system/${SERVICE_NAME}.service" \
                "/etc/systemd/system/${SB_SERVICE_NAME}.service"; do
      if [[ -e "$unit" ]] && ! grep -qi "${PRODUCT_NAME}" "$unit" 2>/dev/null; then
        die "发现同名但不属于本项目的 systemd 服务：$unit。为避免覆盖，安装已停止。"
      fi
    done
    if [[ "$IVPN_NAT_MODE" != "1" ]] && port_in_use 443; then
      die "443 端口已被其他程序占用。请先确认并停用它，或使用 NAT 模式指定自定义端口。"
    fi
  fi
  mkdir -p "$WEB_DATA_DIR"
}

snapshot_file(){
  local path="$1" name="$2"
  if [[ -e "$path" || -L "$path" ]]; then
    cp -a "$path" "${ROLLBACK_DIR}/${name}"
    : > "${ROLLBACK_DIR}/${name}.existed"
  fi
}

restore_file(){
  local path="$1" name="$2"
  if [[ -f "${ROLLBACK_DIR}/${name}.existed" ]]; then
    cp -a "${ROLLBACK_DIR}/${name}" "${path}.rollback"
    mv -f "${path}.rollback" "$path"
  else
    rm -f -- "$path"
  fi
}

snapshot_install(){
  systemctl is-active --quiet "$SERVICE_NAME" 2>/dev/null && WEB_WAS_ACTIVE="1"
  systemctl is-active --quiet "$SB_SERVICE_NAME" 2>/dev/null && SB_WAS_ACTIVE="1"
  systemctl is-active --quiet "${HELPER_SERVICE_NAME}" 2>/dev/null && HELPER_WAS_ACTIVE="1"
  systemctl stop "$SERVICE_NAME" 2>/dev/null || true
  systemctl stop "$SB_SERVICE_NAME" 2>/dev/null || true
  systemctl stop "${HELPER_SERVICE_NAME}" 2>/dev/null || true

  snapshot_file "/etc/systemd/system/${SERVICE_NAME}.service" web.service
  snapshot_file "/etc/systemd/system/${SB_SERVICE_NAME}.service" sing-box.service
  snapshot_file "/etc/systemd/system/${HELPER_SERVICE_NAME}.service" helper.service
  snapshot_file "/etc/systemd/system/${UPDATE_SERVICE_NAME}.service" update.service
  snapshot_file "$BIN_PATH" nodepanel.bin
  snapshot_file "$SB_BIN" sing-box.bin
  if [[ -d "$DATA_DIR" ]]; then
    cp -a "$DATA_DIR" "${ROLLBACK_DIR}/data"
    : > "${ROLLBACK_DIR}/data.existed"
  fi
  ROLLBACK_ARMED="1"
}

rollback_install(){
  ROLLBACK_ARMED="0"
  set +e
  echo -e "${YELLOW}新版本未通过检查，正在恢复上一版...${NC}" >&2
  systemctl stop "$SERVICE_NAME" >/dev/null 2>&1
  systemctl stop "$SB_SERVICE_NAME" >/dev/null 2>&1
  systemctl stop "${HELPER_SERVICE_NAME}" >/dev/null 2>&1

  if [[ -f "${ROLLBACK_DIR}/data.existed" ]]; then
    rm -rf -- "$DATA_DIR"
    cp -a "${ROLLBACK_DIR}/data" "$DATA_DIR"
  fi
  restore_file "/etc/systemd/system/${SERVICE_NAME}.service" web.service
  restore_file "/etc/systemd/system/${SB_SERVICE_NAME}.service" sing-box.service
  restore_file "/etc/systemd/system/${HELPER_SERVICE_NAME}.service" helper.service
  restore_file "/etc/systemd/system/${UPDATE_SERVICE_NAME}.service" update.service
  restore_file "$BIN_PATH" nodepanel.bin
  restore_file "$SB_BIN" sing-box.bin
  [[ -n "$ACME_CONF" && -f "${ROLLBACK_DIR}/acme.conf.existed" ]] && restore_file "$ACME_CONF" acme.conf
  rollback_firewall_rules
  systemctl daemon-reload >/dev/null 2>&1
  [[ "$SB_WAS_ACTIVE" == "1" ]] && systemctl start "$SB_SERVICE_NAME" >/dev/null 2>&1
  [[ "$HELPER_WAS_ACTIVE" == "1" ]] && systemctl start "${HELPER_SERVICE_NAME}" >/dev/null 2>&1
  [[ "$WEB_WAS_ACTIVE" == "1" ]] && systemctl start "$SERVICE_NAME" >/dev/null 2>&1
  echo -e "${GREEN}已恢复安装前的程序、配置与服务状态。${NC}" >&2
}

activate_binaries(){
  mkdir -p /usr/local/bin
  install -m 755 "$BIN_STAGED" "${BIN_PATH}.new"
  mv -f "${BIN_PATH}.new" "$BIN_PATH"
  if [[ -n "${SB_STAGED:-}" ]]; then
    install -m 755 "$SB_STAGED" "${SB_BIN}.new"
    mv -f "${SB_BIN}.new" "$SB_BIN"
  fi
}

resolve_identity(){
  local existing_admin
  if existing_admin="$("$BIN_PATH" has-admin 2>/dev/null)" && [[ -n "$existing_admin" ]]; then
    FRESH_INSTALL="0"
    ADMIN_USER="$existing_admin"
    LOGIN_PATH="$(jq -r '.login_path // empty' "${WEB_DATA_DIR}/settings.json" 2>/dev/null || true)"
    PANEL_PORT="$(jq -r '.panel_port // empty' "${WEB_DATA_DIR}/settings.json" 2>/dev/null || true)"
    ASSET_PATH="$(jq -r '.asset_path // empty' "${WEB_DATA_DIR}/settings.json" 2>/dev/null || true)"
    [[ -z "$LOGIN_PATH" ]] && LOGIN_PATH="login-$(openssl rand -hex 16)"
    [[ -n "$IVPN_PANEL_PORT" ]] && PANEL_PORT="$IVPN_PANEL_PORT"
    [[ -z "$PANEL_PORT" ]] && PANEL_PORT="$(random_port 80)"
    [[ "$ASSET_PATH" =~ ^assets-[0-9a-fA-F]{32}$ ]] || ASSET_PATH="assets-$(openssl rand -hex 16)"
    echo -e "${GREEN}检测到已有安装：保留所有用户、流量、配额、设置与管理员密码。${NC}"
  else
    FRESH_INSTALL="1"
    LOGIN_PATH="login-$(openssl rand -hex 16)"
    ASSET_PATH="assets-$(openssl rand -hex 16)"
    ADMIN_PASS="$(gen_secret 18)"
    if [[ -n "$IVPN_PANEL_PORT" ]]; then
      PANEL_PORT="$IVPN_PANEL_PORT"
      [[ "$PANEL_PORT" =~ ^[0-9]+$ ]] && (( PANEL_PORT >= 1 && PANEL_PORT <= 65535 )) \
        || die "IVPN_PANEL_PORT 必须是 1-65535 之间的数字。"
      [[ "$PANEL_PORT" == "80" ]] && die "80 端口留给证书续期，请换一个。"
      port_in_use "$PANEL_PORT" && die "${PANEL_PORT} 端口已被占用，请换一个。"
    else
      PANEL_PORT="$(random_port 80)"
    fi
  fi

  mkdir -p "$WEB_DATA_DIR"
  cat > "${WEB_DATA_DIR}/settings.json" <<EOJ
{"panel_port": ${PANEL_PORT}, "login_path": "${LOGIN_PATH}", "asset_path": "${ASSET_PATH}"}
EOJ

  if [[ "$FRESH_INSTALL" == "1" ]]; then
    printf '%s\n' "$ADMIN_PASS" | "$BIN_PATH" init-admin --username admin --password-stdin >/dev/null \
      || die "创建管理账号失败。"
  fi
  "$BIN_PATH" set-update-repo "$REPO" >/dev/null || true
  "$BIN_PATH" set-setting installed_release "$RELEASE_TAG" >/dev/null || true
}

write_unit(){
  local dest="$1" content="$2" tmp="$1.tmp.$$"
  printf '%s' "$content" > "$tmp"
  [[ -s "$tmp" ]] || { rm -f "$tmp"; die "写入 $dest 失败。"; }
  mv -f "$tmp" "$dest"
  chmod 644 "$dest"
}

ensure_system_user(){
  getent group "$1" >/dev/null 2>&1 || groupadd --system "$1"
  id -u "$1" >/dev/null 2>&1 || useradd --system --gid "$1" \
    --home-dir /nonexistent --shell /usr/sbin/nologin "$1"
}

fix_data_perms(){
  local sb_dir="${DATA_DIR}/singbox"
  mkdir -p "$sb_dir"
  chown -R "${WEB_USER}:${WEB_USER}" "$DATA_DIR"
  chmod 750 "$DATA_DIR"
  chmod 700 "$WEB_DATA_DIR"
  chgrp -R "$SB_USER" "$sb_dir"
  chmod 2750 "$sb_dir"
  find "$sb_dir" -maxdepth 1 -type f -exec chmod 640 {} +
}

create_services(){
  echo -e "${YELLOW}正在注册 systemd 系统服务...${NC}"
  ensure_system_user "$WEB_USER"
  ensure_system_user "$SB_USER"
  fix_data_perms
  install -d -o root -g "$WEB_USER" -m 750 "$PANEL_CERT_STORE" "${PANEL_CERT_STORE}/versions"

  write_unit "/etc/systemd/system/${SB_SERVICE_NAME}.service" "[Unit]
Description=sing-box (${PRODUCT_NAME})
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=180
StartLimitBurst=10

[Service]
Type=simple
User=${SB_USER}
Group=${SB_USER}
ExecStart=${SB_BIN} run -c ${DATA_DIR}/singbox/config.json
ExecReload=/bin/kill -HUP \$MAINPID
Restart=on-failure
RestartSec=5
LimitNOFILE=infinity
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
LockPersonality=yes
RestrictSUIDSGID=yes
RestrictNamespaces=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
TemporaryFileSystem=${DATA_DIR}:ro
BindReadOnlyPaths=${DATA_DIR}/singbox

[Install]
WantedBy=multi-user.target
"

  write_unit "/etc/systemd/system/${SERVICE_NAME}.service" "[Unit]
Description=${PRODUCT_NAME} Web Manager (Go)
After=network-online.target ${HELPER_SERVICE_NAME}.service
Wants=network-online.target ${HELPER_SERVICE_NAME}.service
StartLimitIntervalSec=180
StartLimitBurst=10

[Service]
Type=simple
User=${WEB_USER}
Group=${WEB_USER}
UMask=0077
ExecStart=${BIN_PATH} serve
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true
PrivateDevices=true
ProtectSystem=strict
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
LockPersonality=true
RestrictSUIDSGID=true
CapabilityBoundingSet=
ReadWritePaths=${DATA_DIR} ${PANEL_CERT_STORE}

[Install]
WantedBy=multi-user.target
"

  write_unit "/etc/systemd/system/${HELPER_SERVICE_NAME}.service" "[Unit]
Description=${PRODUCT_NAME} restricted privilege helper (Go)
After=network.target
Before=${SERVICE_NAME}.service

[Service]
Type=simple
User=root
Group=${WEB_USER}
UMask=0007
RuntimeDirectory=${HELPER_RUN_DIR##*/}
RuntimeDirectoryMode=0750
ExecStart=${BIN_PATH} helper
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
ProtectSystem=strict
ReadWritePaths=${DATA_DIR} -/etc/ufw -/etc/firewalld -/var/lib/ufw -/var/lib/firewalld
LockPersonality=true
RestrictSUIDSGID=true
RestrictAddressFamilies=AF_UNIX AF_NETLINK
CapabilityBoundingSet=CAP_DAC_OVERRIDE CAP_CHOWN CAP_NET_ADMIN CAP_NET_RAW

[Install]
WantedBy=multi-user.target
"

  write_unit "/etc/systemd/system/${UPDATE_SERVICE_NAME}.service" "[Unit]
Description=${PRODUCT_NAME} self-update from signed GitHub Release

[Service]
Type=oneshot
ExecStart=${BIN_PATH} update
"

  systemctl daemon-reload
  systemctl enable "$SB_SERVICE_NAME" >/dev/null 2>&1
  systemctl enable "$HELPER_SERVICE_NAME" >/dev/null 2>&1
  systemctl enable "$SERVICE_NAME" >/dev/null 2>&1
}

prepare_vpn(){
  echo -e "${YELLOW}正在初始化代理协议并实测最优伪装域名...${NC}"
  if [[ -n "$IVPN_LISTEN_PORT" || -n "$IVPN_PUBLIC_PORT" ]]; then
    local listen="${IVPN_LISTEN_PORT:-$IVPN_PUBLIC_PORT}"
    local public="${IVPN_PUBLIC_PORT:-$IVPN_LISTEN_PORT}"
    "$BIN_PATH" nat \
      --vless-listen "$listen" --vless-public "$public" \
      --hy2-listen "$listen" --hy2-public "$public" >/dev/null \
      || die "写入 NAT 端口映射失败。"
  fi
  "$BIN_PATH" install || die "连接方式准备失败。"
  open_firewall
  fix_data_perms
}

product_firewall_rules(){
  printf '%s\n' \
    "443 tcp" "443 udp" "8443 tcp" "2053 udp" \
    "${PANEL_PORT} tcp" "80 tcp"
}

snapshot_firewall_rules(){
  local port proto spec
  FIREWALL_STATE_SAVED="1"
  while read -r port proto; do
    spec="${port}/${proto}"
    if command -v ufw >/dev/null 2>&1 \
       && ufw status 2>/dev/null | awk -v rule="$spec" \
            '$1 == rule && $2 == "ALLOW" { found=1 } END { exit !found }'; then
      UFW_EXISTING_RULES+=" ${spec} "
    fi
    if command -v firewall-cmd >/dev/null 2>&1 \
       && firewall-cmd --permanent --query-port="$spec" >/dev/null 2>&1; then
      FIREWALLD_EXISTING_RULES+=" ${spec} "
    fi
  done < <(product_firewall_rules)
}

rollback_firewall_rules(){
  [[ "$FIREWALL_STATE_SAVED" == "1" ]] || return 0
  local port proto spec firewalld_changed="0"
  while read -r port proto; do
    spec="${port}/${proto}"
    if command -v ufw >/dev/null 2>&1 && [[ "$UFW_EXISTING_RULES" != *" ${spec} "* ]]; then
      ufw --force delete allow "$spec" >/dev/null 2>&1 || true
    fi
    if command -v firewall-cmd >/dev/null 2>&1 \
       && [[ "$FIREWALLD_EXISTING_RULES" != *" ${spec} "* ]]; then
      firewall-cmd --permanent --remove-port="$spec" >/dev/null 2>&1 || true
      firewalld_changed="1"
    fi
  done < <(product_firewall_rules)
  [[ "$firewalld_changed" == "1" ]] && firewall-cmd --reload >/dev/null 2>&1 || true
}

open_firewall(){
  local port
  for port in "$PANEL_PORT" 80; do
    if command -v ufw >/dev/null 2>&1; then
      ufw allow "${port}/tcp" >/dev/null 2>&1 || true
    fi
    if command -v firewall-cmd >/dev/null 2>&1; then
      firewall-cmd --permanent --add-port="${port}/tcp" >/dev/null 2>&1 || true
    fi
  done
  if command -v firewall-cmd >/dev/null 2>&1; then
    firewall-cmd --reload >/dev/null 2>&1 || true
  fi
}

link_panel_cert(){
  local tmp="${PANEL_CERT_STORE}/.web-link.$$"
  ln -s "${PANEL_CERT_STORE}/current" "$tmp"
  mv -Tf "$tmp" "${WEB_DATA_DIR}/panel-cert-current" || die "无法启用面板证书。"
}

issue_self_signed_panel_cert(){
  local host="$1" version="${PANEL_CERT_STORE}/versions/self-signed-$(date -u +%Y%m%dT%H%M%SZ)"
  mkdir -p "$version"
  local san="DNS:localhost,IP:127.0.0.1"
  if [[ "$host" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    san="IP:${host},${san}"
  elif [[ -n "$host" && "$host" != "SERVER_IP" ]]; then
    san="DNS:${host},${san}"
  fi
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
    -days 3650 -subj "/CN=${host:-nodepanel}" \
    -addext "subjectAltName=${san}" \
    -keyout "${version}/key.pem" -out "${version}/fullchain.pem" >/dev/null 2>&1 \
    || die "生成自签面板证书失败。"
  chown -R "${WEB_USER}:${WEB_USER}" "$version"
  chmod 750 "$version"
  chmod 600 "${version}/key.pem" "${version}/fullchain.pem"
  ln -sfn "$version" "${PANEL_CERT_STORE}/current"
  link_panel_cert
}

setup_dns01_cert(){
  local host="$1" acme acme_archive acme_src
  [[ -n "$host" && -n "${CF_TOKEN:-}" ]] || die "DNS-01 需要同时提供域名与 CF_Token。"
  install -d -o root -g "${WEB_USER}" -m 750 "${PANEL_CERT_STORE}"
  export CF_Token="$CF_TOKEN"

  if [[ ! -x "${ACME_HOME}/acme.sh" ]]; then
    install -d -m 700 "${ACME_HOME}"
    acme_archive="${TMP_DIR}/acme.sh-${ACME_VERSION}.tar.gz"
    curl -fsSL --connect-timeout 20 --retry 3 -o "$acme_archive" \
      "https://codeload.github.com/acmesh-official/acme.sh/tar.gz/refs/tags/${ACME_VERSION}" \
      || die "下载 acme.sh 失败。"
    verify_sha256 "$acme_archive" "$ACME_SHA256"
    mkdir -p "${TMP_DIR}/acme-src"
    tar -xzf "$acme_archive" -C "${TMP_DIR}/acme-src" --no-same-owner --no-same-permissions
    acme_src="${TMP_DIR}/acme-src/acme.sh-${ACME_VERSION}"
    (cd "$acme_src" && ./acme.sh --install --home "$ACME_HOME" --no-cron) >/dev/null 2>&1 \
      || die "安装 acme.sh 失败。"
  fi
  acme="${ACME_HOME}/acme.sh"
  echo -e "${YELLOW}正在申请域名证书（DNS-01）...${NC}"
  "$acme" --issue --dns dns_cf -d "$host" --keylength ec-256 --server letsencrypt --force \
    || die "DNS-01 证书签发失败，请检查 Cloudflare Token 权限与 DNS 记录。"

  local version="${PANEL_CERT_STORE}/versions/dns01"
  mkdir -p "$version"
  "$acme" --install-cert -d "$host" --ecc \
    --key-file "${version}/key.pem" \
    --fullchain-file "${version}/fullchain.pem" \
    --reloadcmd "chown -R ${WEB_USER}:${WEB_USER} ${version} && chmod 600 ${version}/key.pem ${version}/fullchain.pem && systemctl restart ${SERVICE_NAME}" \
    || die "安装 DNS-01 证书失败。"
  chown -R "${WEB_USER}:${WEB_USER}" "$version"
  chmod 750 "$version"
  chmod 600 "${version}/key.pem" "${version}/fullchain.pem"
  ln -sfn "$version" "${PANEL_CERT_STORE}/current"
  link_panel_cert
  echo -e "${GREEN}可信域名证书已启用：${host}${NC}"
}

setup_letsencrypt(){
  local host
  host="$("$BIN_PATH" public-host 2>/dev/null || echo "")"

  if [[ -n "${CERT_DOMAIN:-}" && -n "${CF_TOKEN:-}" ]]; then
    setup_dns01_cert "$CERT_DOMAIN"
    LE_ACTIVE="1"
    return 0
  fi

  if [[ "$IVPN_NAT_MODE" == "1" ]]; then
    echo -e "${YELLOW}NAT 模式：面板启用自签 TLS 证书（浏览器首次访问点击信任即可）。${NC}"
    "$BIN_PATH" set-setting panel_allow_self_signed 1 >/dev/null || true
    issue_self_signed_panel_cert "$host"
    LE_ACTIVE="1"
    return 0
  fi

  if [[ -z "$host" || "$host" == "SERVER_IP" || ! "$host" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    die "未检测到公网 IPv4，无法申请 Let's Encrypt 证书。NAT 机器请设置 IVPN_NAT_MODE=1。"
  fi
  if ss -tlnH 'sport = :80' 2>/dev/null | grep -q .; then
    die "80 端口被占用，无法申请可信 HTTPS 证书。"
  fi

  echo -e "${YELLOW}正在申请 Let's Encrypt 短期 IP 证书...${NC}"
  local acme acme_archive acme_src acme_stage hook renew_hook extra=()
  acme_archive="${TMP_DIR}/acme.sh-${ACME_VERSION}.tar.gz"
  curl -fsSL --connect-timeout 15 --retry 3 -o "$acme_archive" \
    "https://codeload.github.com/acmesh-official/acme.sh/tar.gz/refs/tags/${ACME_VERSION}" \
    || die "无法下载 acme.sh。"
  verify_sha256 "$acme_archive" "$ACME_SHA256"
  mkdir -p "${TMP_DIR}/acme-src"
  tar -xzf "$acme_archive" -C "${TMP_DIR}/acme-src" --no-same-owner --no-same-permissions
  acme_src="${TMP_DIR}/acme-src/acme.sh-${ACME_VERSION}"
  (cd "$acme_src" && ./acme.sh --install --home "$ACME_HOME" --no-cron) >/dev/null 2>&1 \
    || die "acme.sh 安装失败。"
  acme="${ACME_HOME}/acme.sh"

  if [[ -n "${IVPN_ACME_STAGING:-}" ]]; then extra+=(--staging); else extra+=(--server letsencrypt); fi

  acme_stage="$ACME_STAGE_DIR"
  install -d -o root -g root -m 700 "$acme_stage"
  install -d -o root -g "$WEB_USER" -m 750 "$PANEL_CERT_STORE" "${PANEL_CERT_STORE}/versions"
  mkdir -p /usr/local/libexec
  hook="/usr/local/libexec/${CLI_NAME}-activate-panel-cert"
  cat > "$hook" <<EOF
#!/bin/bash
set -eE
umask 077
stage='${acme_stage}'
store='${PANEL_CERT_STORE}'
root="\${store}/versions"
current="\${store}/current"
cert="\${stage}/fullchain.pem"
key="\${stage}/key.pem"
openssl x509 -in "\$cert" -checkend 86400 -noout
openssl x509 -in "\$cert" -checkip '${host}' -noout
version="\$root/\$(date -u +%Y%m%dT%H%M%SZ)-\$(openssl rand -hex 4)"
mkdir -m 750 "\$version"
chgrp ${WEB_USER} "\$version"
install -m 600 -o ${WEB_USER} -g ${WEB_USER} "\$cert" "\$version/fullchain.pem"
install -m 600 -o ${WEB_USER} -g ${WEB_USER} "\$key" "\$version/key.pem"
ln -s "\$version" "\${current}.new.\$\$"
mv -Tf "\${current}.new.\$\$" "\$current"
systemctl is-active --quiet ${SERVICE_NAME} && systemctl restart ${SERVICE_NAME} || true
EOF
  chmod 700 "$hook"

  ACME_CONF="${ACME_HOME}/${host}_ecc/${host}.conf"
  snapshot_file "$ACME_CONF" acme.conf

  if "$acme" --issue -d "$host" --standalone --httpport 80 \
       --keylength ec-256 --cert-profile shortlived --days 3 "${extra[@]}" >/dev/null 2>&1 \
     || [[ -s "${ACME_HOME}/${host}_ecc/fullchain.cer" ]]; then
    "$acme" --install-cert -d "$host" --ecc \
      --key-file "${acme_stage}/key.pem" \
      --fullchain-file "${acme_stage}/fullchain.pem" \
      --reloadcmd "$hook" >/dev/null 2>&1 \
      || die "证书安全安装失败。"
    "$hook" || die "证书校验失败。"
    link_panel_cert
    LE_ACTIVE="1"
    echo -e "${GREEN}已启用 Let's Encrypt 证书，浏览器访问无警告。${NC}"
  else
    die "Let's Encrypt 证书申请失败。请检查 80/TCP 放行状态或稍后重试。"
  fi

  renew_hook="/usr/local/libexec/${CLI_NAME}-renew-panel-cert"
  cat > "$renew_hook" <<EOF
#!/bin/bash
set -u
"${acme}" --cron --home "${ACME_HOME}"
EOF
  chmod 700 "$renew_hook"
  write_unit "/etc/systemd/system/${PRODUCT_SLUG}-cert-renew.service" "[Unit]
Description=Renew ${PRODUCT_NAME} IP certificate
After=network-online.target

[Service]
Type=oneshot
ExecStart=${renew_hook}
"
  write_unit "/etc/systemd/system/${PRODUCT_SLUG}-cert-renew.timer" "[Unit]
Description=Check ${PRODUCT_NAME} certificate renewal every 6 hours

[Timer]
OnCalendar=*-*-* 00/6:17:00
RandomizedDelaySec=20m
Persistent=true

[Install]
WantedBy=timers.target
"
  systemctl daemon-reload
  systemctl enable --now "${PRODUCT_SLUG}-cert-renew.timer" >/dev/null 2>&1
}

enable_bbr(){
  local sysctl_conf="/etc/sysctl.d/99-${PRODUCT_SLUG}-bbr.conf"
  modprobe tcp_bbr 2>/dev/null || true
  if ! grep -qw bbr /proc/sys/net/ipv4/tcp_available_congestion_control 2>/dev/null; then
    return 0
  fi
  cat > "$sysctl_conf" <<'SYSCTL'
net.core.default_qdisc=fq
net.ipv4.tcp_congestion_control=bbr
SYSCTL
  echo tcp_bbr > "/etc/modules-load.d/${PRODUCT_SLUG}-bbr.conf"
  sysctl --system >/dev/null 2>&1 || true
}

tune_udp_buffers(){
  local conf="/etc/sysctl.d/99-${PRODUCT_SLUG}-udp.conf" key cur want=7500000 body=""
  for key in net.core.rmem_max net.core.wmem_max; do
    cur="$(sysctl -n "$key" 2>/dev/null || echo 0)"
    [[ "$cur" =~ ^[0-9]+$ && "$cur" -ge "$want" ]] || body+="${key}=${want}"$'\n'
  done
  [[ -n "$body" ]] || return 0
  printf '%s' "$body" > "$conf" 2>/dev/null || return 0
  sysctl -p "$conf" >/dev/null 2>&1 || true
}

start_services(){
  systemctl restart "$SB_SERVICE_NAME" || true
  systemctl restart "$HELPER_SERVICE_NAME"
  systemctl restart "$SERVICE_NAME"
}

verify_services(){
  echo -e "${YELLOW}正在确认服务运行状态...${NC}"
  local i
  systemctl is-active --quiet "$HELPER_SERVICE_NAME" \
    || die "权限助手没有启动。"
  for i in $(seq 1 10); do
    systemctl is-active --quiet "$SERVICE_NAME" && break
    if [[ $i -eq 10 ]]; then
      journalctl -u "$SERVICE_NAME" -n 40 --no-pager || true
      die "管理面板服务没有启动。"
    fi
    sleep 1
  done
}

panel_url(){
  local host
  host="${CERT_DOMAIN:-$("$BIN_PATH" public-host 2>/dev/null || echo "SERVER_IP")}"
  [[ -z "$host" || "$host" == "SERVER_IP" ]] && host="你的服务器IP"
  echo "https://${host}:${PANEL_PORT}/${LOGIN_PATH}"
}

verify_panel_https(){
  local host url body attempt curl_tls=()
  host="${CERT_DOMAIN:-$("$BIN_PATH" public-host 2>/dev/null || echo "127.0.0.1")}"
  url="$(panel_url)"
  body="${TMP_DIR}/panel-health.html"
  [[ "$IVPN_NAT_MODE" == "1" ]] && curl_tls=(-k)
  for attempt in $(seq 1 10); do
    if curl --fail --silent --max-time 5 --noproxy '*' "${curl_tls[@]}" \
      --resolve "${host}:${PANEL_PORT}:127.0.0.1" -o "$body" "$url"; then
      break
    fi
    [[ "$attempt" -eq 10 ]] && die "管理页面 HTTPS 健康检查失败。"
    sleep 1
  done
  grep -Fq "action=\"/${LOGIN_PATH}\"" "$body" \
    || die "管理页面返回内容异常，已自动回滚。"
}

write_install_result(){
  local url env_tmp
  url="$(panel_url)"
  env_tmp="$(mktemp "${RESULT_FILE}.XXXXXX")"
  {
    printf 'IVPN_ACCESS_URL=%q\n' "$url"
    printf 'IVPN_USERNAME=%q\n' "$ADMIN_USER"
    printf 'IVPN_PANEL_PORT=%q\n' "$PANEL_PORT"
    printf 'IVPN_LOGIN_PATH=%q\n' "$LOGIN_PATH"
  } > "$env_tmp"
  chmod 600 "$env_tmp"
  mv -Tf "$env_tmp" "$RESULT_FILE"
}

print_result(){
  local url
  url="$(panel_url)"
  echo ""
  if command -v qrencode >/dev/null 2>&1; then
    qrencode -t utf8 -m 2 "$url" 2>/dev/null || true
  fi
  echo_line
  echo -e "${GREEN}${PRODUCT_NAME} ${RELEASE_TAG} (Go 单二进制版) 安装完成${NC}"
  echo_line
  echo -e "访问地址：${YELLOW}${url}${NC}"
  echo "管理账号：${ADMIN_USER}"
  if [[ -n "$ADMIN_PASS" ]]; then
    echo -e "管理密码：${YELLOW}${ADMIN_PASS}${NC}"
  else
    echo "管理密码：保留原有密码不变"
  fi
  echo ""
  "$BIN_PATH" info 2>/dev/null || true
  echo_line
  echo "常用运维命令："
  echo "  ${CLI_NAME} info              查看访问地址与放行端口"
  echo "  ${CLI_NAME} reset-password    重置管理员密码"
  echo "  ${CLI_NAME} reset-path        更换随机登录路径"
  echo "  ${CLI_NAME} repair            重建 sing-box 配置并重启"
  echo "  ${CLI_NAME} nat               配置或查看 NAT 端口映射"
  echo "  ${CLI_NAME} backup            热备份数据库（WAL 安全快照）"
  echo "  ${CLI_NAME} update            从 GitHub Release 校验并更新"
  echo_line
}

main(){
  check_root
  validate_repo
  init_private_tmp
  echo_line
  echo -e "${GREEN}${PRODUCT_NAME} ${RELEASE_TAG} 安装脚本（Go 纯静态单二进制版）${NC}"
  echo_line
  install_dependencies
  check_dependencies_ready
  check_existing_install
  download_nodepanel_binary
  install_singbox_core
  snapshot_install
  activate_binaries
  resolve_identity
  create_services
  snapshot_firewall_rules
  prepare_vpn
  enable_bbr
  tune_udp_buffers
  setup_letsencrypt
  start_services
  verify_services
  verify_panel_https
  write_install_result
  ROLLBACK_ARMED="0"
  print_result
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  main "$@"
fi
