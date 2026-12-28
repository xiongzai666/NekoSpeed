<div align="center">

<img src="docs/nekospeed-icon.png" width="120" alt="NekoSpeed 图标">

# NekoSpeed

机场（代理订阅）批量测速与检测工具。基于 [mihomo](https://github.com/MetaCubeX/mihomo) 内核拨号，支持一键输出 MiaoKo 风格 PNG 结果图与结构化 JSON，并提供零外部依赖的内嵌 Web UI 与轻量 WebView Android 客户端。

[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](https://www.gnu.org/licenses/gpl-3.0)
[![Go](https://img.shields.io/badge/Go-1.25+-00ADD8.svg)](https://go.dev)
[![mihomo](https://img.shields.io/badge/mihomo-v1.19.36-2ea44f.svg)](https://github.com/MetaCubeX/mihomo)
[![CI & Release](https://github.com/xiongzai666/NekoSpeed/actions/workflows/ci-release.yml/badge.svg)](https://github.com/xiongzai666/NekoSpeed/actions/workflows/ci-release.yml)
[![Sync Mihomo Auto Release](https://github.com/xiongzai666/NekoSpeed/actions/workflows/sync-mihomo.yml/badge.svg)](https://github.com/xiongzai666/NekoSpeed/actions/workflows/sync-mihomo.yml)
[![Update GeoIP](https://github.com/xiongzai666/NekoSpeed/actions/workflows/update-geoip.yml/badge.svg)](https://github.com/xiongzai666/NekoSpeed/actions/workflows/update-geoip.yml)
[![Android](https://img.shields.io/badge/Android-8.0+-3DDC84.svg)](android/)

</div>

> 本项目最初源自原 `KaWaIDeSuNe/NekoSpeed`（现已独立维护），重点扩展了重新设计的内嵌 Web UI（含可拖拽拓扑分栏、SSE 节流看板与一键更新 IP 库）、接口访问令牌鉴权（`-web-token`）、物理网卡自动绑定（防本地 TUN 干扰）、高精度离线多 MMDB + 在线容灾 GeoIP 引擎、精准流媒体 / AI 解锁与 RFC 5780 STUN NAT 探测、深色高对比度主题渲染、轻量 WebView Android 客户端，以及每日自动同步 `mihomo` 内核与 GeoIP 数据库的 GitHub Actions 流水线。
>
> **开源协议**：因核心依赖 `mihomo`（GPL-3.0）静态编译进产物，本项目整体遵循 **GPL-3.0** 协议开源（见 [LICENSE](LICENSE)）。

---

## 目录

- [核心特性](#核心特性)
- [快速开始](#快速开始)
- [内嵌 Web UI 指南](#内嵌-web-ui-指南)
- [CLI 用法与参数参考](#cli-用法与参数参考)
- [输出产物与主题](#输出产物与主题)
- [核心工程机制](#核心工程机制)
- [Android 客户端](#android-客户端)
- [GitHub Actions 自动化流水线](#github-actions-自动化流水线)
- [仓库结构与文档索引](#仓库结构与文档索引)
- [开源协议与第三方合规](#开源协议与第三方合规)

---

## 核心特性

- **吞吐与延迟测速**：支持多线程 / 单线程下载测速（每秒速度序列、平均速度、峰值速度、单节点流量上限 `-max-mb`）、TLS RTT 与 HTTPS 延迟测量（基于 `httptrace` 精确计时）。
- **并发探测与下载串行保护**：延迟、流媒体/AI 解锁、拓扑与 NAT 支持多节点并发探测（默认 `-concurrency 6`）；探测阶段完成后立即释放并发槽位，大流量下载测速通过独立信号量自动串行执行，兼顾整体耗时与带宽测试准确度。
- **流媒体解锁检测（10 项）**：YouTube、Netflix、Disney+、B 站港澳台、DAZN、Abema、巴哈姆特、Steam、Spotify、TikTok。
- **AI 服务可用性检测（8 项）**：OpenAI (ChatGPT)、Copilot、Gemini、Llama (MetaAI)、Claude、Perplexity、Sora、Grok。
- **入口 / 出口拓扑分析**：直连探测节点入口 IP 与代理实测落地真实 IP（Cloudflare Trace + 多源 GeoIP / 本地 MMDB），按接入簇聚合并输出入口 / 出口拓扑表。
- **UDP NAT 类型探测**：基于 STUN（RFC 5780）优先通过支持 `OTHER-ADDRESS` 的标准服务器并直连解析绕过 TUN Fake-IP，识别 `FullCone`、`RestrictedCone`、`PortRestrictedCone`、`Symmetric`（无法确认时保守回退 `Unknown`）。
- **智能过滤与命名**：自动跳过“剩余流量 / 套餐到期 / 官网 / 重置”等提示类伪节点（`-skip-info`），支持正则白名单（`-filter`）与黑名单（`-exclude`），并自动提取订阅名称作为文件名前缀。
- **21 款渲染主题**：包含 `default`、16 款无底纹浅色色相主题与 4 款深色高对比度主题，文字颜色随底色亮度自动反白或深灰适配。

---

## 快速开始

### 方式一：下载预编译产物（推荐）

前往 [GitHub Releases](https://github.com/xiongzai666/NekoSpeed/releases) 下载对应平台单文件二进制或归档包（含 `SHA256SUMS.txt` 校验）：

- **Windows**：直接双击 `nekospeed-windows-amd64.exe`（无命令行参数时自动在 `http://127.0.0.1:18189` 启动内嵌 Web UI 并打开默认浏览器）；也可在 PowerShell / CMD 中通过 CLI 运行。
- **macOS / Linux**：解压后赋予可执行权限（`chmod +x nekospeed-*`），在终端执行 `-web` 或 CLI 命令。

### 方式二：从源码构建

需要 **Go 1.25+**（`go.mod` 当前依赖 `github.com/metacubex/mihomo v1.19.36`）：

```bash
# 仅构建当前平台二进制
go build -o nekospeed ./cmd/nekospeed

# 交叉编译桌面全平台（Windows / macOS / Linux）及 Android jniLibs（需配置 NDK）
./scripts/build.sh
```

跨平台产物默认输出至 `dist/` 目录，包含 `windows-amd64`、`windows-arm64`、`darwin-amd64`、`darwin-arm64`、`linux-amd64`、`linux-arm64`；若环境中已安装 Android NDK，还将同步编译 `android/app/src/main/jniLibs/arm64-v8a/libnekospeed.so`（设置 `ANDROID_ABIS="arm64 amd64"` 可同时构建 `x86_64` 模拟器库）。

---

## 内嵌 Web UI 指南

内嵌 Web UI 的前端资源（`internal/webui/static/` 中的 `index.html`、`app.css`、`app.js`）通过 `go:embed` 直接打包进单文件可执行程序，无需部署额外静态目录。

### 启动与访问控制

```bash
# 仅本机回环访问（默认）
./nekospeed -web 127.0.0.1:18189

# 监听局域网或远程端口时，建议配置 -web-token（或环境变量 NEKOSPEED_WEB_TOKEN）开启鉴权
./nekospeed -web 0.0.0.0:18189 -web-token "your-secret-token"
```

> **安全说明**：监听非回环地址（如 `0.0.0.0`）且未设置 `-web-token` / `NEKOSPEED_WEB_TOKEN` 时，控制台会输出安全警告。所有写操作接口均启用同源/CSRF 校验（`Sec-Fetch-Site` / `Origin` / `Content-Type`）；开启令牌后，所有 `/api/*` 与 `/files/*` 请求均需携带 `Authorization: Bearer <token>`、`X-NekoSpeed-Token`、`?token=` 或登录 Cookie；浏览器首次访问遇 `401` 时会自动弹出令牌输入框并保存在本地会话中。

### 操作工作流

1. **紧凑工作台与三模式导入**：采用左右可分栏精简工作台与顶栏状态集成设计（含「更新 IP 库」并发更新、程序版本检查与桌面端一键自更新浮层及运行环境指示；桌面端下载前强制比对 `SHA256SUMS.txt` 并支持一键重启生效，Android 端点击后跳转 GitHub Release 页面下载新版 APK）。支持「订阅链接 / 本地文件 / 粘贴文本」切换与 `.yaml` / `.txt` 拖拽上传；粘贴多行节点、`proxies:` 或分享链接时自动切换至「粘贴文本」，替换来源时自动重置未锁定订阅名。
2. **测前挑节点与场景预设**：提供一键场景预设（综合评测 / 仅测速 / 仅解锁省流 / 全项 + NAT）及自定义测试项，点击「挑节点」即可在不触发测速的情况下预览全部节点，支持关键词搜索、一键排除倍率节点与按需勾选目标节点。
3. **流式看板与可拖拽拓扑分栏**：测试期间通过 SSE（`event: node`）实时推送单节点结果，前端按动画帧合批刷新表格（含延迟分档配色、解锁状态标识与节点筛选）并展示阶段进度、可用节点数、峰值速度与 ETA；入口 / 出口拓扑双栏之间支持鼠标拖拽调节宽度（`22%`–`78%`，自动记忆比例并支持双击 / 键盘复位）及点击 IP 一键复制。
4. **免重测即时重绘与画廊视图**：测完后无需重新发起网络请求，可直接更换配色主题、排序规则、自定义水印或带宽标题前缀（例如 `1Gbps` 或 `上海电信@1Gbps`）重新渲染全套 PNG（渲染页脚自动标注系统本地时区，支持中文地区与城市中文映射），并在全宽画廊与支持滚轮缩放的灯箱中浏览对比。
5. **导出与历史管理**：支持一键复制高清 PNG 到剪贴板（含非 HTTPS 环境兼容回退）、导出 UTF-8 BOM CSV（含入口 / 出口城市与 ASN / 组织字段）、下载 JSON，以及在历史记录抽屉中切换查看、单条删除或批量清理过往报告（便携模式下默认保存在可执行文件同级 `out/web/<时间戳>/`）。

---

## CLI 用法与参数参考

### 常用命令示例

```bash
# 全量测试（测速 + 流媒体 + AI + 拓扑 + NAT）
./nekospeed -sub "https://example.com/sub" -o out/

# 仅测速并按平均速度降序排序，排除倍率节点
./nekospeed -sub "https://example.com/sub" -tests speed -sort speed -exclude "2x|3x|倍率"

# 使用本地 Clash 配置 + 过滤地区 + 走代理拉取订阅 + 指定离线 GeoIP 数据库
./nekospeed -config clash.yaml -tests speed,media -filter "香港|日本" -proxy "http://127.0.0.1:7890" -mmdb GeoLite2-ASN.mmdb
```

### 全部参数（`cmd/nekospeed/main.go`）

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-sub` | - | 订阅链接或本地文件路径（自动识别 Clash YAML 或分享链接） |
| `-config` | - | 本地 Clash 配置文件路径（等价于 `-sub` 本地文件） |
| `-proxy` | 环境变量 `HTTPS_PROXY` | 拉取订阅或检查/下载更新时使用的 HTTP/SOCKS5 代理（如 `http://127.0.0.1:7890`，不影响测速直连） |
| `-tests` | `all` | 测试项，逗号分隔：`speed,latency,media,ai,topo,nat` 或 `all` |
| `-threads` | `8` | 测速下载并发线程数（`1-32`） |
| `-duration` | `10` | 单节点测速时长（秒，`1-30`） |
| `-max-mb` | `0` | 单节点下载测速流量上限（MB，`0` 表示不限制） |
| `-single` | `false` | 单线程测速（等价于 `-threads 1`） |
| `-filter` | - | 节点名白名单正则 |
| `-exclude` | - | 节点名黑名单正则（如 `倍率\|到期\|官网`） |
| `-skip-info` | `true` | 自动跳过“剩余流量 / 到期时间 / 官网”等提示类伪节点 |
| `-sort` | 保持订阅原序 | 结果排序方式：`speed`（平均速度降序）、`latency`（延迟升序）、留空保持原序 |
| `-concurrency` | `6` | 并发探测的节点数（下载测速内部受独立信号量保护，单节点串行执行） |
| `-o` | `out` | 输出目录 |
| `-mmdb` | - | MaxMind MMDB 路径（支持 City / ASN / Country 等库，缺失字段在线补全） |
| `-font` | 自动探测 | 自定义中文字体路径（Windows 探测 `%WINDIR%\Fonts` 等，跨平台自动匹配系统字体） |
| `-watermark` | 无 | 图片水印文字 |
| `-bandwidth` | 自动折算 | 本地带宽或标题后缀（如 `1Gbps` 或 `上海电信@1Gbps`），未指定时按峰值折算 |
| `-name` | 自动提取 | 覆盖自动提取的订阅名称，用于文件名前缀与图片标题 |
| `-theme` | `default` | 渲染主题名（如 `default`、`sky_light`、`nord_dark` 等，见下文清单） |
| `-speed-url` | 内置大文件 | 自定义下载测速文件 URL（默认 Cloudflare / Google 大文件） |
| `-ping-url` | `http://www.gstatic.com/generate_204` | HTTPS/TLS 延迟测试地址 |
| `-ping-count` | `4` | 每节点延迟测试次数 |
| `-preflight` | `true` | 测试前采样多公共 DNS 并 TCP 探活，锁定可用服务器 IP 并过滤 Fake-IP |
| `-web` | - | 启动内嵌 Web UI 并指定监听地址（如 `127.0.0.1:18189` 或 `:18189`） |
| `-web-token` | 环境变量 `NEKOSPEED_WEB_TOKEN` | Web UI 接口鉴权令牌；非空时保护 `/api/*` 与 `/files/*` |
| `-version` | `false` | 输出当前版本号与平台架构并退出 |
| `-check-update` | `false` | 检查 GitHub 最新 Release 版本并退出（支持 `-proxy`） |
| `-update` | `false` | 桌面端一键原地更新：拉取 `SHA256SUMS.txt` 强制校验摘要后原子替换当前可执行文件（支持 `-proxy`） |

### 支持的订阅格式

- **Clash / Mihomo YAML**：标准 `proxies:` 节点列表，支持 `mihomo` 全系协议，并自动展开顶层 `hosts:` 域名/IP 映射（兼容精确匹配、`*.`、`+.`/`.` 通配符及链式跳转，同时为未显式设置 SNI 的 TLS 节点保留原域名作默认 SNI）。
- **分享链接订阅（Base64 编码或纯文本逐行）**：`ss://`、`ssr://`、`vmess://`、`vless://`、`trojan://`、`hysteria://` / `hy://`、`hysteria2://` / `hy2://`（支持 `mport` 多端口、`pinSHA256`、`allowInsecure`）、`tuic://`、`anytls://`、`snell://`，兼容 `h2` / `httpupgrade` 等传输参数。

---

## 输出产物与主题

每次测试会在输出目录下按 `<订阅名>_<YYYYMMDD_HHMMSS>_*`（未提取到订阅名时按 `<YYYYMMDD_HHMMSS>_*`）生成以下文件：

| 文件名 | 内容说明 |
|---|---|
| `*_speed.png` | 测速结果图（延迟色块、平均/峰值速度、每秒速度迷你柱状图、UDP NAT 类型） |
| `*_media.png` | 10 项流媒体平台解锁矩阵图 |
| `*_ai.png` | 8 项 AI 平台可用性检测矩阵图 |
| `*_full.png` | 综合宽图（同时开启 `speed` 与 `media`/`ai` 时生成） |
| `*_topology.png` | 入口 / 出口拓扑聚合表（开启 `topo` 时生成） |
| `*_result.json` | 完整结构化测试结果（用于归档、`ReRender` 重绘或 Android/第三方消费） |

**内置 21 款主题**：
- **经典默认**：`default`
- **浅色系（16 款）**：`rose_light`、`peach_light`、`amber_light`、`yellow_light`、`lime_light`、`green_light`、`mint_light`、`teal_light`、`cyan_light`、`sky_light`、`azure_light`、`blue_light`、`indigo_light`、`violet_light`、`purple_light`、`pink_light`
- **深色系（4 款）**：`nord_dark`、`tokyo_dark`、`forest_dark`、`sunset_dark`

---

## 核心工程机制

针对国内网络环境与本地代理干扰，程序在运行时默认启用以下防护（排查思路与真实案例详见 [问题排查与防护机制](docs/troubleshooting.md)）：

1. **物理网卡自动绑定（防 TUN 套代理）**：自动扫描系统默认路由对应的物理网卡（过滤 `Mihomo`、`Clash`、`utun`、`wintun`、`sing-box`、`tailscale` 等虚拟接口），通过 `dialer.DefaultInterface` 直绑物理网卡发送测速与预检流量；当本机开启 TUN 且未显式指定 `-proxy`/环境变量代理、拉取订阅遇到 `403` 时，也会自动切换至物理网卡直连重试。
2. **多公共 DNS + 直连 DoH 兜底与 QUIC 兼容**：每次测试前先清空全局 `DefaultHosts` 防止 Web UI 跨任务残留，随后并发查询阿里、腾讯、114、Cloudflare、Google 53 端口 DNS；当宿主机网络拦截 53 端口或返回 Fake-IP（IPv4 `198.18.0.0/15`、IPv6 `fc00::/7` / `2001:2::/48`）时，自动经物理网卡直连 IP 字面量 DoH（`223.5.5.5`、`1.12.12.12`、`1.1.1.1`）补救并挂载反 Fake-IP 代理域名解析器，再对候选 IP 做 TCP 握手探活。对于未显式配置 `InitialPacketSize` 的 QUIC 系出站（TUIC / Hysteria2 / Hysteria / ShadowQUIC），自动锁定 RFC 9000 最小初始包长 `1200` 字节，规避部分 VPN / PPPoE / 移动网络的 PMTU 丢包握手超时。
3. **多源与离线分层 GeoIP 引擎**：
   - **离线多库自动加速**：程序按 `NEKOSPEED_GEOIP_DIR` → 当前工作目录 `geoip/` → 可执行文件同级 `geoip/` 顺序自动探测离线库，加载 `GeoCN.mmdb`（国内双栈省市区县 + 运营商）、`ipinfo_lite.mmdb`（日更全球国家 + ASN，若缺失则自动回退 `GeoLite2-ASN.mmdb`）与 `GeoLite2-City.mmdb`（全球城市中文名）。可在 Web UI 顶栏环境与 GeoIP 状态浮层中点击**「更新 IP 库」**一键并发下载校验，优先拉取本仓 `geoip-latest` Release 并自动回退至上游公开镜像；如本机配置了 `NEKOSPEED_IPINFO_TOKEN`，亦可直连 IPinfo 官方下载 `ipinfo_lite.mmdb`。
   - **在线容灾与物理落地校准**：本地未安装离线库时，优先走国际源（`ip-api.com` → `api.ip.sb` → `ipwho.is` → `get.geojs.io`），仅对判定为中国大陆（`CN`）或本机公网 IP 再触发国内高精接口（纯真 CZ88 → Mir6 → 百度大数据 → 太平洋电脑网），避免海外 IP 浪费国内额度与多余 RTT，并保留 24 小时进程级缓存与 3 分钟故障冷却；代理出口优先通过 Cloudflare Trace 实测真实落地 IP 与国家代码，再由本地 MMDB 或国际在线源补全城市、省区与 ASN / 组织信息（`colo` 机房三字码不再写入城市或省区，避免误标为真实出口城市）。
4. **快速熔断与连接生命周期管理**：单次延迟探测限超时 `6s`，连续 2 次失败或 100% 丢包时立即记录真实底层错误并跳过后续测速、解锁与拓扑探测；下载测速严格受独立信号量保护且在结束时释放底层 `proxyDialer.Close()`，避免并发连接堆积或“全 0 假成功”。
5. **高精度解锁与 NAT 协议校验**：Disney+ 对接 Bamgrid `/devices`（兼容 `201` / `200`）→ `/token`（裸 Token + `forbidden-location` 识别）→ GraphQL `refreshToken`（解析 `extensions.sdk.session` 支持状态与国家码）；Claude 对接官方 `api.anthropic.com/v1/messages`；TikTok 优先 `/explore` 提取地区并兼容首页兜底；同节点 OpenAI / Sora 探测自动去重，Netflix 解锁非自制剧即短路，全系请求使用 Chrome 131 UA。

---

## Android 客户端

`android/` 目录提供基于系统 `WebView` 的轻量级 Android 壳端（`ComponentActivity` + `enableEdgeToEdge()`），直接承载内嵌 Web UI 并以本地服务形式驱动 Go 核心引擎，使移动端与桌面端共享完整测速、流媒体/AI 解锁、拓扑渲染与报告画廊能力：

- **W^X 兼容与 16 KB 页对齐**：通过 Android NDK（优先 `aarch64-linux-android26-clang`，兼容回退 `android21`）开启 `CGO_ENABLED=1` 与 `-linkmode=external`，附加 `-Wl,-z,max-page-size=16384 -Wl,-z,common-page-size=16384` 编译为 `android/app/src/main/jniLibs/arm64-v8a/libnekospeed.so`；配合 `useLegacyPackaging = true` 与 `extractNativeLibs="true"` 由系统解压至 `nativeLibraryDir`，彻底绕过 Android 10+ 应用私有目录禁止执行代码的 W^X（Write XOR Execute）限制，并满足 Android 15+ 16 KB 内存页设备要求。
- **前台服务保活与本地安全通信**：`NekoSpeedServerService`（`foregroundServiceType="dataSync"`）释放内置 `NotoSansCJKsc-Regular.otf` 至 `files/fonts/`，自动创建 `files/geoip` 与 `files/out` 并注入 `NEKOSPEED_GEOIP_DIR`、`NEKOSPEED_OUT_DIR`、`NEKOSPEED_FONT_PATH`、`NEKOSPEED_ANDROID_SHELL=1`、`NEKOSPEED_NO_BROWSER=1`，以随机 32 位 Hex 令牌启动 `libnekospeed.so -web 127.0.0.1:0 -web-token <token>`；通过 `network_security_config.xml` 仅对 `127.0.0.1` 放行明文回环连接，同时适配 Android 15 `onTimeout` 回调收敛，Android 端默认并发数设为 `concurrency = 4`。
- **`NekoAndroid` JS 桥接**：通过 `NekoWebBridge` 向前端暴露 `window.NekoAndroid`，支持 VPN / 全局代理冲突横幅提醒、原生剪贴板复制、PNG「存到相册」（`Pictures/NekoSpeed`，Android 10 以下回退系统分享）、系统「分享」、UTF-8 BOM CSV 导出、深浅主题与运行态同步，以及 `window.__nekoHandleBack()` 分层返回键关闭浮层。
- **常用构建命令**：

```bash
# 编译桌面全平台及 Android arm64-v8a libnekospeed.so，并下载内置中文字体
# 如需追加 x86_64 模拟器支持，可执行：ANDROID_ABIS="arm64 amd64" ./scripts/build.sh
./scripts/build.sh

cd android
./gradlew testReleaseUnitTest assembleRelease   # 运行 JVM 单测并构建 Release APK（未配正式签名时自动回退 debug 签名）
```

> 详细架构、JS 桥接契约与签名配置说明见 [Android 客户端开发文档](docs/android-client.md)，历史阶段记录见 [Android 实施进度](docs/android-progress.md)。

---

## GitHub Actions 自动化流水线

工作流配置位于 `.github/workflows/`，全部采用 Node 24 原生 Action 主版本（`actions/checkout@v7`、`actions/setup-go@v7`、`actions/setup-java@v6`、`gradle/actions/setup-gradle@v6`、`actions/upload-artifact@v7`、`actions/download-artifact@v8`、`softprops/action-gh-release@v3`）：

1. **[Sync Mihomo Auto Release](.github/workflows/sync-mihomo.yml)**：
   - 每日 UTC `02:00`（北京时间 `10:00`）定时检查，亦支持在 Actions 页面通过 `Run workflow` 手动触发（可选 `force_release` 强制基于当前代码重发版）。
   - 查询 `MetaCubeX/mihomo` 最新正式版 Tag 并更新依赖，运行全量单测、6 平台交叉编译与 Android `arm64-v8a` APK 构建（含 `readelf -lW` 16 KB 页对齐检查与 `apksigner` 验签），将 `nekospeed_<tag>_android-arm64.apk` 并入统一 `SHA256SUMS.txt` 自动发布至 Releases；若同 UTC 日期已有同名 Tag，自动追加短提交号（如 `v2026.11.13-v1.19.34-<sha>`）避免冲突。
2. **[CI & Tag Release](.github/workflows/ci-release.yml)**：
   - 监听 `main` / `master` / `feat/**` / `fork/**` 分支推送、PR 与 `v*` 标签推送，分为 3 个作业：
     - `test-and-build`：执行 Go 单元测试并构建 6 桌面平台产物（上传 `desktop-release`）。
     - `build-android`（并行）：在分支、PR 与标签流水线中均自动交叉编译 `libnekospeed.so`、校验 16 KB ELF `LOAD` 对齐、下载 `NotoSansCJKsc-Regular.otf`、执行 `./gradlew testReleaseUnitTest assembleRelease` 与 `apksigner` 验签，产出 `nekospeed_<version>_android-arm64.apk`（上传 `android-release`）。
     - `release`：仅在 `v*` 标签推送时触发，汇总 `desktop-release` 与 `android-release` 产物，生成统一 `SHA256SUMS.txt` 并发布 GitHub Release。
3. **[Update GeoIP Databases](.github/workflows/update-geoip.yml)**：
   - 每日 UTC `03:00`（北京时间 `11:00`）定时拉取 `GeoCN.mmdb`、`GeoLite2-City.mmdb`、`GeoLite2-ASN.mmdb`；若仓库 Secrets 中配置了 `IPINFO_TOKEN`（推荐免费申请，切勿写入代码），同步拉取日更 `ipinfo_lite.mmdb`，校验后发布至固定 Release 标签 `geoip-latest`（`make_latest: false`，不干扰软件版本发布）。

> **可选 Android Release 正式签名 Secrets**：如需让 CI 使用自有发布证书签名 APK，可在仓库 `Settings -> Secrets and variables -> Actions` 配置 `ANDROID_KEYSTORE_BASE64`、`ANDROID_KEYSTORE_PASSWORD`、`ANDROID_KEY_ALIAS` 与 `ANDROID_KEY_PASSWORD` 4 项 Secrets。仅当 4 项均非空时 CI 才会解码密钥库至 `$RUNNER_TEMP/release.keystore` 签名；未配置时自动发出 `::notice::` 并由 Gradle 回退为调试签名，确保开箱即可产出可安装测试的 APK。

---

## 仓库结构与文档索引

```text
NekoSpeed/
├── cmd/nekospeed/                 # CLI 参数解析与 Web UI 入口（Windows 无参双击自启 Web UI）
├── internal/
│   ├── runner/                    # 测试编排、并发与串行信号量控制、ReRender 重绘、标题格式化
│   ├── webui/                     # Web UI HTTP 服务端、SSE 推送、令牌鉴权与 static/ 前端资源
│   ├── updater/                   # GitHub Release 版本检查、SHA-256 强制校验与桌面端原子自更新
│   ├── subscription/              # 订阅拉取、重试/HTTP1.1 降级、Clash YAML 与分享链接解析
│   ├── nodepool/                  # mihomo 代理封装、物理网卡自动绑定、多 DNS 预检防 Fake-IP
│   ├── tester/                    # 延迟（httptrace）、下载测速与 STUN NAT 类型探测
│   ├── unlock/                    # 流媒体（10 项）与 AI 服务（8 项）解锁检测
│   ├── geo/                       # 本地与节点 GeoIP（纯真/百度/太平洋/CF Trace/国际源/MMDB）及拓扑聚合
│   ├── render/                    # 纯 Go PNG 报告渲染引擎（21 款主题、系统字体自适应）
│   ├── report/                    # JSON 报告持久化与契约校验
│   └── model/                     # 共享数据模型与拨号器抽象
├── android/                       # Android 轻量 WebView 壳端工程（Gradle + Kotlin + NekoAndroid 桥接）
├── scripts/                       # build.sh（全平台与 Android jniLibs 原生库构建）与 package.sh
├── .github/workflows/             # CI 测试、mihomo 自动升级与多平台/APK 发布工作流
└── docs/
    ├── troubleshooting.md         # 常见故障排查与核心工程防护说明
    ├── android-client.md          # Android 轻量 WebView 壳端架构、JS 桥接与 CI 构建说明
    ├── android-progress.md        # Android 历史阶段实施进度与真机测试记录
    └── desktop-client.md          # 原生桌面客户端（Fyne）技术规划方案（未实现）
```

---

## 开源协议与第三方合规

本项目整体遵循 **GPL-3.0**（见 [LICENSE](LICENSE)）。分发 CLI、Web UI 或 Android APK 二进制产物时，须一并提供本仓库对应源码。

| 组件 / 数据 | 许可 / 用途说明 |
|---|---|
| `github.com/metacubex/mihomo` (`v1.19.36`) | GPL-3.0；节点协议解析与底层拨号（静态链接，决定本仓主协议） |
| `NotoSansCJKsc-Regular.otf`（Android 内置） | SIL Open Font License 1.1；厂商 ROM 字体异常时的 PNG 渲染兜底 |
| `golang.org/x/image`、`golang.org/x/text`、`github.com/miekg/dns` | BSD-3-Clause；图像渲染、GBK 转码与多源 DNS 解析 |
| `gopkg.in/yaml.v3`、`github.com/pion/stun`、`github.com/oschwald/maxminddb-golang` | MIT；YAML 配置、STUN NAT 探测与 MMDB 读取 |
| Android 端（AndroidX Core / Activity KTX / Kotlin Coroutines 等） | Apache-2.0 |
| GeoIP 数据库与在线接口 | 离线库支持 `GeoCN.mmdb`（[ljxi/GeoCN](https://github.com/ljxi/GeoCN)）、`ipinfo_lite.mmdb`（IP address data powered by [IPinfo](https://ipinfo.io), **CC BY-SA 4.0**）与 `GeoLite2-City.mmdb` / `GeoLite2-ASN.mmdb`（MaxMind GeoLite2, **CC BY-SA 4.0**，镜像来自 [P3TERX/GeoLite.mmdb](https://github.com/P3TERX/GeoLite.mmdb)）；可通过环境变量 `NEKOSPEED_GEOIP_DIR` 自定义库目录、`NEKOSPEED_IPINFO_TOKEN` 配置本地直下 Token（GitHub Actions 自动发布请在仓库 Secrets 中设置 `IPINFO_TOKEN`）。未配置离线库时在线兜底使用 `ip-api.com`、`api.ip.sb`、`ipwho.is`、`get.geojs.io`、Cloudflare Trace、纯真 CZ88、Mir6、百度大数据、太平洋电脑网、Bilibili 接口 |

**免责声明**：本项目仅用于网络质量测试与学习研究，请遵守当地法律法规与服务商条款；测速及解锁结果受本地网络、节点负载与第三方平台策略变更影响，仅供参考。
