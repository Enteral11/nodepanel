# 更新日志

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
