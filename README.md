<div align="center">

# NodePanel

**自建 VPN 面板 —— 一条命令装好，网页上点几下就能用**

给家人朋友分连接，不需要懂 Linux

[![在线演示](https://img.shields.io/badge/在线演示-立即体验-0071e3)](https://enteral11.github.io/nodepanel/)
[![许可证](https://img.shields.io/badge/许可证-GPL--3.0-blue)](LICENSE)
![系统](https://img.shields.io/badge/系统-Debian%2012%2B%20%7C%20Ubuntu%2022.04%2B-orange)
![架构](https://img.shields.io/badge/架构-x86__64%20%7C%20ARM64-green)

[**在线演示**](https://enteral11.github.io/nodepanel/) · [快速开始](#快速开始) · [安装指南](INSTALL.md) · [常见问题](INSTALL.md#常见问题) · [扩展功能](#扩展功能)

</div>

---

[![概览](docs/images/dashboard.png)](https://enteral11.github.io/nodepanel/)

---

## 这是什么

把你自己的服务器变成一台专属 VPN。装好之后你会得到一个网页，在上面：

- **添加用户与配额** —— 起个名字，可选流量上限（GB）与到期日期，超限自动暂停
- **发给家人** —— 一条教程链接 + 一个访问码，对方照着页面就能装好
- **看用量与趋势** —— 谁在线、用了多少流量、近 7 天流量趋势一目了然

你只需要一台服务器。其他都是自动的。

## 为什么用它

| | 现成的机场 | 手动搭建 | **NodePanel** |
| :--- | :---: | :---: | :---: |
| 服务器属于谁 | 机场主 | 你自己 | **你自己** |
| 需要懂技术吗 | 不需要 | 要会 Linux | **不需要** |
| 流量经过谁 | 机场主 | 只有你 | **只有你** |
| 跑路 / 被封风险 | 有 | 没有 | **没有** |
| 给家人用 | 各自买 | 逐个配 | **网页上点几下** |
| 费用 | 按月付费 | 只付服务器 | **只付服务器** |

## 快速开始

在一台 **Debian 12 / Ubuntu 22.04** 的服务器上，用 root 执行：

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/Enteral11/nodepanel/main/install.sh)
```

会问你几个问题（服务器是什么类型、端口怎么填），然后自动装好。
**约 30 秒 – 2 分钟**（Go 纯静态单二进制，零 Python 依赖），结束时给出面板地址和密码。

<details>
<summary><b>不想用向导？直接安装</b></summary>

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/Enteral11/nodepanel/main/install-webui.sh)
```

端口受限（NAT）的服务器需要多指定几个端口，见 [安装指南](INSTALL.md)。
</details>

> **完全不懂 Linux？** 看 [安装指南](INSTALL.md) —— 从怎么连服务器开始讲。

## 功能

<table>
<tr>
<td width="50%" valign="top">

**管理**

- 用户增删、暂停、恢复、一键重置
- 用户流量配额（GB）与到期日期自动暂停
- 教程链接 + 访问码分离发送
- 近 7 天流量趋势柱状图与在线状态

</td>
<td width="50%" valign="top">

**连接**

- VLESS + REALITY（主力，最难被识别）
- Hysteria2（弱网 / 丢包时用）
- AnyTLS、TUIC（兼容备用）
- 智能订阅：一条链接适配所有客户端

</td>
</tr>
<tr>
<td valign="top">

**维护**

- 面板内一键检查并修复
- 面板内一键更新（SHA-256 校验）
- 网页端一键热备份与上传恢复
- 安全登录日志与操作审计日志查看

</td>
<td valign="top">

**部署**

- 自动申请 HTTPS 证书
- 自动配置防火墙
- 自动开启 BBR 加速
- 支持公网 IP / NAT / 容器

</td>
</tr>
</table>

## 界面

<table>
<tr>
<td width="50%"><img src="docs/images/users.png" alt="用户管理"></td>
<td width="50%"><img src="docs/images/settings.png" alt="设置"></td>
</tr>
<tr>
<td align="center"><b>用户管理</b><br>每人独立的教程链接与订阅</td>
<td align="center"><b>设置</b><br>协议、证书、端口一目了然</td>
</tr>
</table>

## 客户端支持

| 平台 | 推荐 | 说明 |
| :--- | :--- | :--- |
| iPhone / iPad | Karing、sing-box MT | 面板里有下载按钮 |
| Android | Karing、v2rayNG | |
| Windows | sing-box、v2rayN | |
| macOS | sing-box、v2rayN | |
| Clash Verge | 也支持 | 面板会返回 Clash 配置 |

**同一条订阅链接通用** —— 客户端自己识别格式，不用分别发。

## Go 单二进制架构（v2.1）

NodePanel 已全面演进为 **纯 Go 静态单二进制架构**（`CGO_ENABLED=0`，已清理旧版 Python 遗留代码），将 Web 面板、CLI、最小权限 root helper、Apple Design 前端资源与纯 Go SQLite 全部打包为单个可执行文件：

- **零 Python / venv / pip 依赖**：`install-webui.sh` 直接下载并校验 `nodepanel-linux-{amd64|arm64}`，彻底告别 128MB/256MB 小内存 VPS 装机与更新 OOM
- **常驻内存 ~15–25MB**：启动耗时毫秒级，完全兼容 v1.x 的 `panel.db` 数据库与现有订阅链接，老用户可无损平滑升级
- **本地秒级预览**：编译后直接执行单条命令即可拉起含演示数据的本地交互式预览

```bash
# 本地编译并启动演示预览（自动创建临时演示数据）
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o nodepanel ./cmd/nodepanel
./nodepanel preview --addr 127.0.0.1:18443

# 交叉编译 Linux x86_64 / ARM64 静态单文件
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/nodepanel-linux-amd64 ./cmd/nodepanel
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o dist/nodepanel-linux-arm64 ./cmd/nodepanel
```

## 常用命令

装完后 SSH 到服务器可以执行：

| 命令 | 作用 |
| :--- | :--- |
| `nodepanel info` | 查看访问地址、账号、要放行的端口 |
| `nodepanel reset-password` | 重置管理密码 |
| `nodepanel reset-path` | 换一个登录地址 |
| `nodepanel repair` | 连不上时重建配置并重启 |
| `nodepanel nat` | 查看或配置 NAT VPS 端口映射 |
| `nodepanel update` | 从 GitHub Release 校验 SHA-256 并原地更新 |
| `nodepanel backup` | 热备份全部用户和设置（WAL 安全快照） |
| `nodepanel restore <file>` | 校验并从备份文件恢复数据库 |

完整列表见 [安装指南](INSTALL.md#常用命令)。

## 扩展功能

<details>
<summary><b>住宅代理落地</b> —— 让网站看到的 IP 是住宅代理</summary>

出网流量交给上游 SOCKS5 / HTTP 代理，**用户的连接方式和订阅链接都不变**。

面板「设置 → 高级设置 → 住宅代理落地」，或命令行：

```bash
nodepanel relay socks5 proxy.example.com 1080 --username U --password P
nodepanel relay --off      # 关闭，恢复直连
```
</details>

<details>
<summary><b>中转落地</b> —— 本机作为入口机，把流量推给另一台落地机</summary>

适合「入口机线路好但会被封，落地机干净」的场景。两台都装本面板：

1. **落地机**上点「我是落地机，导出接入参数」，拿到参数
2. **入口机**上填进「中转落地」

```bash
nodepanel uplink vless-reality <落地机IP> 443 --uuid U --sni S --public-key K --short-id I
nodepanel uplink --off
```

两个功能可**叠加**：`用户 → 入口机 → 落地机 → 住宅代理 → 目标`
</details>

## 安全设计

- 面板以**非特权用户**运行；特权操作经过一个只接受白名单命令的 root helper
- 代理内核**独立低权限**运行，配置只读挂载
- 密码 bcrypt 哈希，登录失败限流并临时锁定
- 更新走 **Ed25519 签名 + 逐文件 SHA-256** 双重校验，失败自动回滚
- 未登录访问任何受保护路径统一返回 404

## 环境要求

| 项目 | 要求 |
| :--- | :--- |
| 系统 | Debian 12+ / Ubuntu 22.04+（需 systemd） |
| 架构 | x86_64 或 ARM64 |
| 内存 | 512MB 建议；128MB–256MB 亦可流畅运行（常驻 ~20MB） |
| 网络 | 公网 IPv4；端口受限环境见 [安装指南](INSTALL.md) |

## 遇到问题

1. **面板打不开** —— 多半是端口没在商家后台放行（[排查](INSTALL.md#面板打不开)）
2. **客户端连不上** —— 检查协议端口是否放行；或在首页点「检查并修复」
3. **忘记密码** —— SSH 执行 `nodepanel reset-password`

更多见 [安装指南的常见问题](INSTALL.md#常见问题)。

## 许可

基于 [iwantruncom/renrenVPN](https://github.com/iwantruncom/renrenVPN)（GPL-3.0）修改而来，
以 **GPL-3.0** 分发。第三方依赖与致谢见 [NOTICE.md](NOTICE.md)。

自用不受限制；对外分发时须保留许可声明并提供完整源码。

---

<div align="center">
<sub>如果你觉得有用，欢迎点个 Star ⭐</sub>
</div>
