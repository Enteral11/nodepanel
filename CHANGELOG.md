# 更新日志

## v2.3.1 (2026-12-09)

精简 Web 面板导航结构，移除「中转/落地」板块并同步刷新文档与双语在线演示站。

### 改进

- **移除 Web 面板「中转/落地」板块**：
  - 桌面端顶部导航与移动端底部栏统一精简为「概览 / 用户 / 设置」三栏（移动端网格调整为 `repeat(3, minmax(0, 1fr))`）。
  - 移除 `/egress` 与 `/settings/export-uplink` 路由及对应页面模板、CSS、前端脚本与词条（访问 `/egress` 返回 404）；底层 `panel.db` 与 `sing-box` 配置完全向后兼容。
  - 首页「连通性自检」仅在历史配置中实际启用了 CLI 出口策略时才展示出网策略项，常规场景下界面更清爽。
- **文档截图与在线演示同步**：
  - 重新拍摄三栏清爽版中英文界面预览截图（`docs/images/*.png`），移除未引用的 `egress.png`。
  - 同步更新 `README.md`、`README_EN.md` 与 GitHub Pages 中英文在线演示站。

## v2.3.0 (2026-12-09)

Docker 容器内原生 `sing-box` 进程托管（真正开箱即用） + 全站零依赖中英双语界面与国际化英文文档。

### 新增

- **Docker 内置 `sing-box` 进程托管器（`--manage-singbox`）**：
  - 新增 `internal/singbox/supervisor.go`，在 Docker 或其他无 systemd 的 Linux 环境中自动激活进程内子进程托管（也可通过 `IVPN_MANAGE_SINGBOX=1` 显式控制）。
  - 容器首次启动自动完成管理员账号初始化（支持 `IVPN_ADMIN_USER` / `IVPN_ADMIN_PASSWORD` / `IVPN_LOGIN_PATH` / `IVPN_PUBLIC_HOST` 环境变量或自动生成并打印）、REALITY 密钥与最优伪装域名探测、代理证书生成与 `sing-box` 拉起。
  - 面板增删用户或修改配置时直接由 Go 进程平滑重启 `sing-box`，异常崩溃自动退避拉起，容器收到 `SIGTERM` 时优雅关闭 HTTP 服务与 `sing-box` 子进程。
  - 更新 `Dockerfile`（内置 `HEALTHCHECK` 与 `IVPN_MANAGE_SINGBOX=1`）和 `docker-compose.yml`。
- **零依赖中 / 英双语界面（i18n）**：
  - 新增 `internal/web/i18n.go` 与 `/lang/{zh|en}` 切换接口，自动根据浏览器 `Accept-Language` 匹配中文或英文，并在顶栏及登录页提供 Apple 风格 `EN / 中文` 一键切换胶囊（Cookie 持久化）。
  - 全站页面（概览、用户、中转/落地、设置、登录、两步验证）及前端 `app.js` 动态交互文案（复制反馈、健康自检、实时刷新状态标签）全面双语化。
- **英文文档与双语在线演示站**：
  - 新增完整英文文档 [README_EN.md](README_EN.md) 并在 `README.md` 顶部互链。
  - 在线演示站同步上线英文版（<https://enteral11.github.io/nodepanel/en/>），支持在演示站内实时切换中英文。

## v2.2.0 (2026-12-09)

全面补齐高频运维体验、两步验证（2FA）、告警通知、Docker 多架构部署与零中断热加载 TLS 工程细节。

### 新增

- **按月自动重置流量 & 手动一键清零**：
  - 用户支持配置「每月自动清零日（1–28）」与可选中文「备注」（如「老妈 iPhone」），到期日自动归零已用流量并在未过期的情况下自动恢复使用。
  - 用户卡片新增「清零流量」按钮（`POST /users/{name}/reset-traffic`）。
- **自定义节点名称前缀 & 自定义域名支持**：
  - 设置页「高级设置」支持配置「节点名称前缀」（如 `🇯🇵 日本-1`），同步生效于 Base64 / Clash / sing-box 订阅与客户端配置标题。
  - 服务器地址（面板与 `nodepanel set-host`）同时支持公网 IPv4 与自定义域名。
- **用户即时搜索与 Apple 分段筛选**：用户列表新增即时搜索框（匹配名称或备注）及 Apple 风格分段胶囊筛选（全部 / 在线 / 已暂停 / 即将到期）。
- **HTTPS 证书到期提醒 & 一键连通性自检**：首页「服务器」卡片展示证书剩余有效天数，并提供一键自检按钮（`POST /api/health-check`），实测当前 REALITY SNI 握手延迟（ms）、内核运行状态与出网策略连通性。
- **首页轻量实时刷新**：新增只读 `GET /api/overview` 接口，前台可见时每 20 秒静默刷新在线人数与流量，切到后台自动暂停轮询。
- **管理员 TOTP 两步验证（2FA）**：纯 Go 实现标准 RFC 6238 TOTP（零外部服务依赖），支持 Apple 密码 / Google Authenticator 扫码绑定、启用时生成 8 个一次性恢复码（SHA-256 哈希存储）以及独立的 Apple 风格两步验证登录页。
- **全部设备下线**：设置页新增「全部设备下线」按钮（`POST /settings/logout-all`），一键递增 `session_epoch` 作废全部历史登录会话。
- **Telegram Bot / 通用 Webhook 告警通知**：设置页支持配置 Telegram Bot 与 HTTP JSON Webhook，并支持保存即测试发送；在用户流量达 80% 预警、超限/到期自动暂停、连续登录失败（≥3 次）及证书 7 天内到期时自动推送告警。
- **一键干净卸载**：新增 `nodepanel uninstall`（默认保留 `/etc/nodepanel` 数据，加 `--purge` 彻底清除）。
- **Docker & Docker Compose 多架构支持**：新增 `Dockerfile` 与 `docker-compose.yml`，并在 GitHub Actions 中自动构建推送 `linux/amd64` + `linux/arm64` 镜像至 GHCR。

### 改进

- **HTTPS 证书零中断热加载**：`nodepanel serve` 改用 `tls.Config.GetCertificate` 按文件修改时间自动热加载续期后的证书，续期期间不断开现有管理与订阅连接。
- **单测与在线演示同步升级**：新增月度重置/80% 预警、TOTP 2FA 全流程、节点前缀/自定义域名、实时 API/健康检查与全设备下线测试；刷新全部文档截图与 GitHub Pages 在线演示站至 v2.2.0。

## v2.1.0 (2026-12-08)

全面迈入纯 Go 架构：补齐配额/到期管控、7 天流量趋势图、网页端热备份与审计日志、纯 Go 安装器与原生 CLI 更新命令，精简仓库移除旧 Python 遗留代码，启用 GitHub Actions 自动构建发布。

### 新增

- **用户流量配额（GB）与到期日期管控**：
  - 支持在新建或编辑用户时设置流量上限（GB）与到期日期（`YYYY-MM-DD`），在用户卡片中以 Apple 风格进度条（蓝/琥珀/红三态）实时展示用量占比。
  - 面板服务每分钟自动巡检 `EnforceLimits()`，超限或到期自动暂停用户并同步重启 `sing-box` 断开连接。
  - 订阅响应头 `Subscription-Userinfo` 输出真实的 `total=` 与 `expire=` Unix 时间戳，主流客户端（Karing / Clash / v2rayN 等）可直接显示剩余流量与到期时间。
- **近 7 天流量趋势柱状图**：首页概览新增纯 SVG 零依赖柱状图（严格 CSP 合规，无任何内联 `style` 或外部图表库），自动适配浅色与深色模式，展示每日合计流量与 7 日峰值。
- **网页端一键热备份与上传恢复**：设置页新增「备份与恢复」卡片，支持 `GET /settings/backup`（SQLite `VACUUM INTO` WAL 安全热快照下载）与 `POST /settings/restore`（CSRF + 32MB 上限 + SQLite 完整性与核心表校验 + 原子恢复并重建 `sing-box`）。
- **网页端安全与操作审计日志**：设置页新增可折叠的「安全与操作日志」卡片，直观展示近期登录记录（时间/账号/IP/结果）与管理操作记录。
- **原生 Go CLI 补齐**：新增 `nodepanel update`（自动请求最新 GitHub Release、校验 `SHA256SUMS.txt`、原子替换二进制并自动回滚与重启服务）、`nodepanel nat`、`nodepanel set-update-repo`、`nodepanel install`；`backup` / `restore` 升级为 WAL 安全快照与完整性校验。
- **GitHub Actions 自动构建与发布**：新增 `.github/workflows/release.yml`，推送 `v*` 标签自动运行单元测试、交叉编译 `linux/amd64`、`linux/arm64`、`windows/amd64` 静态单二进制、生成 `SHA256SUMS.txt` 并发布 GitHub Release。

### 改进

- **纯 Go 原生安装器**：全面重写 `install-webui.sh`，直接从 GitHub Releases 下载对应架构的 `nodepanel-linux-{amd64|arm64}` 并校验 `SHA256SUMS.txt`，彻底移除 Python / `venv` / `pip` 依赖，安装耗时缩短至 30 秒 – 2 分钟，128MB/256MB 小内存 VPS 也能零 OOM 安装与平滑升级。
- **仓库纯 Go 精简**：移除已淘汰的旧版 Python 代码与脚本（`app/`、`requirements.txt`、`requirements.lock`、`release.py`、`tools/render_preview.py`），项目结构清爽聚焦。
- **演示与截图同步更新**：`nodepanel preview` 自动填充 7 日流量趋势、配额/到期与审计日志演示数据；同步刷新 `docs/images/*.png` 与在线演示站（<https://enteral11.github.io/nodepanel/>）。

## v2.0.0 (2026-12-08)

Go 单二进制重写 + Apple Design（HIG）界面重构 + 中转/落地保存 Bug 修复。

### 新增

- **Go 纯静态单二进制版（`CGO_ENABLED=0`）**：将 Web 面板、CLI、最小权限 Linux root helper、Apple Design 前端资源、纯 Go SQLite、二维码生成与 V2Ray gRPC 流量统计全部打包进单个可执行文件（~13–14 MB，实测常驻内存 ~20 MB），彻底告别 512MB 小内存 VPS 安装与更新 OOM。
- **100% 兼容 v1.x 数据库**：直接复用现有 `panel.db` 与用户订阅链接，老用户可无损平滑迁移。
- **本地一键预览命令**：执行 `nodepanel preview --addr 127.0.0.1:18443` 即可零依赖拉起含演示数据的本地交互式面板。
- **在线演示站**：部署于 GitHub Pages（<https://enteral11.github.io/nodepanel/>），README 顶部新增一键预览入口。
- **完整单元测试与集成测试**：新增 `go test ./...` 覆盖数据库生命周期、叠加出口链与 UDP 防泄漏规则、未登录 404 隐身、登录/CSRF、用户增删与订阅格式。

### 改进

- **基于 Apple Design Skill（HIG）全面重做界面与交互**：
  - 采用 Apple 双层材质体系：毛玻璃顶栏分段胶囊导航与移动端四栏矢量底栏作为功能层，`#f5f5f7` 分组画布与 `16px` 连续圆角纯色卡片作为内容层。
  - 全站原生跟随系统深色模式（`prefers-color-scheme: dark`）、高对比度（`prefers-contrast: more`）、减弱透明度（`prefers-reduced-transparency`）与减弱动态效果（`prefers-reduced-motion`）。
  - 全部文本与按钮对比度达到 WCAG AA（≥ 4.5:1），状态指标采用圆点/形状+文字双重表达并补齐 ARIA 无障碍语义。
  - 重新生成全部文档界面预览图（`docs/images/*.png`）。
- **仓库地址统一**：将文档与安装脚本中的旧仓库名 `2337312664/nodepanel` 统一更新为 `Enteral11/nodepanel`。

### 修复

- **修复「中转 / 落地」页表单误提交到更新接口的问题**：拆分出独立的 `POST /egress` 路由（Go v2.0 与 Python v1.x 均已同步修复），仅校验保存住宅代理与中转落地字段并支持失败自动回滚，不再误触 `/settings/update` 或覆盖基础服务器配置。
- **修复多项界面与交互细节缺陷**：清除深色主按钮底部残留的旧版蓝色阴影；修复登录页与设置页密码框「显示」按钮错位；修复移动端底栏 4 项挤在 3 列网格的问题；修复 Clash 订阅说明内联加粗异常断行；修复设置页「命令行救援」与落地参数导出页 JSON 一键复制失效问题，并移除导出页内联 `onclick` 以满足严格 CSP。
