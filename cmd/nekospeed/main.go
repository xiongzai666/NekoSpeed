// NekoSpeed — 机场测速工具（CLI 一次性命令 + 内嵌 Web UI）。
// 参考 miaospeed 架构：mihomo 内核作拨号层，输出复刻 MiaoKo 风格的 PNG 结果图 + JSON。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/metacubex/mihomo/component/resolver"

	"nekospeed/internal/runner"
	"nekospeed/internal/updater"
	"nekospeed/internal/webui"
)

func main() {
	updater.CleanupOldBinary()
	resolver.DisableIPv6 = false
	var (
		source      = flag.String("sub", "", "订阅链接或本地文件路径（Clash YAML 或分享链接订阅）")
		config      = flag.String("config", "", "本地 Clash 配置文件路径（等价于 -sub 的本地文件）")
		tests       = flag.String("tests", "all", "测试项，逗号分隔：speed,latency,media,ai,topo,nat 或 all")
		threads     = flag.Int("threads", 8, "测速线程数（1-32）")
		duration    = flag.Int("duration", 10, "测速时长秒（1-30）")
		single      = flag.Bool("single", false, "单线程测速（等价于 -threads 1）")
		filter      = flag.String("filter", "", "节点名包含过滤正则（白名单）")
		exclude     = flag.String("exclude", "", "节点名排除过滤正则（黑名单，如 官网|剩余|倍率）")
		skipInfo    = flag.Bool("skip-info", true, "自动跳过剩余流量/到期时间/官网等提示类伪节点")
		sortBy      = flag.String("sort", "", "结果排序方式：留空（订阅原序）、speed（速度降序）、latency（延迟升序）")
		maxMB       = flag.Int("max-mb", 0, "单节点下载测速最大流量上限 MB（0 表示不限制）")
		concurrency = flag.Int("concurrency", 6, "同时探测的节点数（下载测速内部自动单节点串行，避免抢带宽）")
		outDir      = flag.String("o", "out", "输出目录")
		mmdb        = flag.String("mmdb", "", "MaxMind GeoIP2 mmdb 文件路径（不提供则用在线 API）")
		fontPath    = flag.String("font", "", "自定义中文字体路径（默认自动探测系统字体）")
		watermark   = flag.String("watermark", "", "图片水印文字（默认无水印）")
		name        = flag.String("name", "", "订阅名称，用于输出文件名前缀（覆盖自动提取）")
		speedURL    = flag.String("speed-url", "", "自定义测速文件 URL（默认 Google/Cloudflare 大文件）")
		pingURL     = flag.String("ping-url", "http://www.gstatic.com/generate_204", "延迟测试地址")
		pingCount   = flag.Int("ping-count", 4, "每节点延迟测试次数")
		bandwidth   = flag.String("bandwidth", "", "本地带宽标签（如 1Gbps/1000Mbps），未指定时自动取测速峰值")
		preflight   = flag.Bool("preflight", true, "测试前探测服务器 IP 可达性并锁定活 IP（应对 DDNS 轮换 IP 被封锁）")
		theme       = flag.String("theme", "", "渲染主题名称（如 blue_dark），为空时随机选择")
		proxy       = flag.String("proxy", "", "拉取订阅或检查更新使用的代理（如 http://127.0.0.1:7890 或 socks5://127.0.0.1:1080），默认读取 HTTPS_PROXY 环境变量")
		web         = flag.String("web", "", "启动内嵌 Web UI（如 :18189 或 18189），非空即启用")
		webToken    = flag.String("web-token", os.Getenv("NEKOSPEED_WEB_TOKEN"), "Web UI 访问令牌（非空时启用接口鉴权，也可通过 NEKOSPEED_WEB_TOKEN 环境变量设置）")
		versionFlag = flag.Bool("version", false, "输出当前版本信息并退出")
		checkUpdate = flag.Bool("check-update", false, "检查 GitHub 最新版本并退出（支持 -proxy）")
		doUpdate    = flag.Bool("update", false, "检查并原地更新当前桌面端程序（强制校验 SHA-256，支持 -proxy）")
	)
	flag.Parse()

	if *versionFlag {
		fmt.Printf("NekoSpeed %s (%s/%s)\n", runner.Version, runtime.GOOS, runtime.GOARCH)
		return
	}

	if *checkUpdate || *doUpdate {
		runSelfUpdate(*doUpdate, *proxy)
		return
	}

	outFlagSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "o" {
			outFlagSet = true
		}
	})

	// Windows 下直接双击 exe（无命令行参数）时默认启动内嵌 Web UI，避免黑框一闪而过。
	if runtime.GOOS == "windows" && len(os.Args) == 1 && *web == "" && *source == "" && *config == "" {
		*web = "127.0.0.1:18189"
	}

	if *web != "" {
		if fp := strings.TrimSpace(*fontPath); fp != "" {
			_ = os.Setenv("NEKOSPEED_FONT_PATH", fp)
		}
		if outFlagSet && strings.TrimSpace(*outDir) != "" {
			_ = os.Setenv("NEKOSPEED_OUT_DIR", strings.TrimSpace(*outDir))
		}
		addr := *web
		if !strings.Contains(addr, ":") {
			addr = ":" + addr
		}
		fatalIf(webui.ServeWithToken(addr, *webToken), "Web UI")
		return
	}

	src := *source
	if src == "" {
		src = *config
	}
	if src == "" {
		fmt.Fprintln(os.Stderr, "错误：必须提供 -sub <订阅URL|文件> 或 -config <clash.yaml>")
		flag.Usage()
		os.Exit(2)
	}

	_, err := runner.Run(context.Background(), runner.Options{
		Source:      src,
		Tests:       *tests,
		Threads:     *threads,
		Duration:    *duration,
		Concurrency: *concurrency,
		PingCount:   *pingCount,
		Single:        *single,
		Filter:        *filter,
		Exclude:       *exclude,
		SkipInfoNodes: *skipInfo,
		SortBy:        *sortBy,
		MaxMB:         *maxMB,
		OutDir:        *outDir,
		MMDB:        *mmdb,
		FontPath:    *fontPath,
		Watermark:   *watermark,
		Name:        *name,
		SpeedURL:    *speedURL,
		PingURL:     *pingURL,
		Bandwidth:   *bandwidth,
		Preflight:   *preflight,
		Theme:       *theme,
		Proxy:       *proxy,
	}, func(format string, args ...any) {
		fmt.Printf(format+"\n", args...)
	})
	fatalIf(err, "执行测速")
}

func runSelfUpdate(apply bool, proxy string) {
	ctx := context.Background()
	chk, err := updater.Check(ctx, updater.CheckOptions{
		CurrentVersion: runner.Version,
		Proxy:          proxy,
	})
	fatalIf(err, "检查更新")

	fmt.Printf("当前版本：%s\n最新版本：%s\n发布页面：%s\n", chk.CurrentVersion, chk.LatestVersion, chk.ReleaseURL)
	if !chk.HasUpdate {
		fmt.Println("当前已是最新版本，无需更新。")
		return
	}
	if !apply {
		if chk.CanSelfUpdate {
			fmt.Printf("发现新版本（%s），运行 `nekospeed -update` 即可校验 SHA-256 并自动更新。\n", chk.AssetName)
		} else if chk.CantUpdateReason != "" {
			fmt.Printf("发现新版本：%s\n", chk.CantUpdateReason)
		}
		return
	}
	if !chk.CanSelfUpdate {
		fmt.Fprintf(os.Stderr, "无法自动更新：%s\n请前往发布页手动下载：%s\n", chk.CantUpdateReason, chk.ReleaseURL)
		os.Exit(1)
	}

	lastStage := ""
	lastPct := -10
	res, err := updater.Apply(ctx, updater.ApplyOptions{
		Check: chk,
		Proxy: proxy,
		OnProgress: func(stage string, pct int) {
			if stage != lastStage && (pct-lastPct >= 10 || pct <= 10 || pct >= 85) {
				fmt.Printf("[%3d%%] %s\n", pct, stage)
				lastStage = stage
				lastPct = pct
			}
		},
	})
	fatalIf(err, "自动更新")
	fmt.Printf("更新完成：%s → %s\nSHA-256：%s\n请重新启动 NekoSpeed 以使用新版本。\n", res.OldVersion, res.NewVersion, res.SHA256)
}

func fatalIf(err error, what string) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s失败: %v\n", what, err)
		os.Exit(1)
	}
}
