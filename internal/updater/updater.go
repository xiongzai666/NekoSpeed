// Package updater 提供桌面端版本检查、SHA-256 强制校验与原子原地自更新能力；
// Android 端与只读/开发态运行环境自动降级为仅检查并引导跳转 GitHub Release 页面。
package updater

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// GitHub Release 更新源定义（包级变量以便单测替换）。
var (
	LatestReleaseAPIURL   = "https://api.github.com/repos/xiongzai666/NekoSpeed/releases/latest"
	DefaultReleasePageURL = "https://github.com/xiongzai666/NekoSpeed/releases/latest"

	isTempExeFn = isTempOrTestExe
)

const (
	checkTimeout        = 20 * time.Second
	downloadTimeout     = 5 * time.Minute
	maxAPIResponseBytes = 2 << 20   // 2 MiB
	maxChecksumBytes    = 256 << 10 // 256 KiB
	maxAssetBytes       = 150 << 20 // 150 MiB
)

var (
	dateTagRe = regexp.MustCompile(`^v?(\d{4})\.(\d{1,2})\.(\d{1,2})(?:-v?(\d+)\.(\d+)\.(\d+))?(?:-(.+))?$`)
	semverRe  = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-(.+))?$`)
)

// ReleaseAsset 对应 GitHub Release 中的单个附件元数据。
type ReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	HTMLURL     string         `json:"html_url"`
	Body        string         `json:"body"`
	Draft       bool           `json:"draft"`
	Prerelease  bool           `json:"prerelease"`
	PublishedAt string         `json:"published_at"`
	Assets      []ReleaseAsset `json:"assets"`
}

// CheckOptions 控制版本检查的目标平台、当前版本与代理。
type CheckOptions struct {
	CurrentVersion string
	GOOS           string
	GOARCH         string
	ExePath        string
	Proxy          string
}

// CheckResult 描述一次 GitHub Release 检查的结果。
type CheckResult struct {
	CurrentVersion   string `json:"currentVersion"`
	LatestVersion    string `json:"latestVersion"`
	HasUpdate        bool   `json:"hasUpdate"`
	ReleaseURL       string `json:"releaseUrl"`
	PublishedAt      string `json:"publishedAt,omitempty"`
	ReleaseNotes     string `json:"releaseNotes,omitempty"`
	AssetName        string `json:"assetName,omitempty"`
	AssetURL         string `json:"assetUrl,omitempty"`
	AssetSize        int64  `json:"assetSize,omitempty"`
	ChecksumURL      string `json:"checksumUrl,omitempty"`
	CanSelfUpdate    bool   `json:"canSelfUpdate"`
	CantUpdateReason string `json:"cantUpdateReason,omitempty"`
	CheckedAt        string `json:"checkedAt"`
}

// ApplyOptions 控制桌面端原地更新的行为与进度回调。
type ApplyOptions struct {
	Check      *CheckResult
	Proxy      string
	ExePath    string
	GOOS       string
	GOARCH     string
	OnProgress func(stage string, pct int)
}

// ApplyResult 记录完成原地替换后的关键信息。
type ApplyResult struct {
	OldVersion      string `json:"oldVersion"`
	NewVersion      string `json:"newVersion"`
	ExePath         string `json:"exePath"`
	BackupPath      string `json:"backupPath,omitempty"`
	SHA256          string `json:"sha256"`
	RestartRequired bool   `json:"restartRequired"`
}

// Check 查询 GitHub Latest Release，对比当前版本并评估当前环境是否支持一键自更新。
func Check(ctx context.Context, opts CheckOptions) (*CheckResult, error) {
	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(opts.GOARCH)
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	curVer := strings.TrimSpace(opts.CurrentVersion)

	client, err := newHTTPClient(opts.Proxy)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()

	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(cctx, http.MethodGet, LatestReleaseAPIURL, nil)
	if err != nil {
		return nil, fmt.Errorf("构造检查更新请求失败: %w", err)
	}
	req.Header.Set("User-Agent", userAgent(curVer))
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 GitHub 更新源失败（若网络受限请在高级参数中填写代理）: %s", sanitizeErrURL(err, LatestReleaseAPIURL))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, fmt.Errorf("GitHub API 触发频率限制（HTTP %d），请稍后重试或配置代理", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub 更新检查返回异常状态 HTTP %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取更新响应失败: %w", err)
	}
	if len(raw) > maxAPIResponseBytes {
		return nil, fmt.Errorf("更新响应体积超出限制")
	}

	var rel githubRelease
	if err := json.Unmarshal(raw, &rel); err != nil {
		return nil, fmt.Errorf("解析 GitHub Release 元数据失败: %w", err)
	}

	tag := strings.TrimSpace(rel.TagName)
	if tag == "" || strings.EqualFold(tag, "geoip-latest") || rel.Draft || rel.Prerelease {
		return nil, fmt.Errorf("未找到可用的正式发布版本")
	}

	releaseURL := sanitizeHTTPURL(rel.HTMLURL)
	if releaseURL == "" {
		releaseURL = DefaultReleasePageURL
	}

	res := &CheckResult{
		CurrentVersion: curVer,
		LatestVersion:  tag,
		HasUpdate:      IsNewer(curVer, tag),
		ReleaseURL:     releaseURL,
		PublishedAt:    strings.TrimSpace(rel.PublishedAt),
		ReleaseNotes:   summarizeReleaseNotes(rel.Body, 420),
		CheckedAt:      time.Now().Format(time.RFC3339),
	}

	asset, checksum := SelectAsset(tag, goos, goarch, rel.Assets)
	if asset != nil {
		res.AssetName = asset.Name
		res.AssetURL = sanitizeHTTPURL(asset.BrowserDownloadURL)
		res.AssetSize = asset.Size
	}
	if checksum != nil {
		res.ChecksumURL = sanitizeHTTPURL(checksum.BrowserDownloadURL)
	}

	canPath, pathReason := CanSelfUpdatePath(opts.ExePath, goos)
	switch {
	case !canPath:
		res.CanSelfUpdate = false
		res.CantUpdateReason = pathReason
	case asset == nil || res.AssetURL == "":
		res.CanSelfUpdate = false
		res.CantUpdateReason = fmt.Sprintf("该版本未提供 %s/%s 对应的自更新安装包，请前往 Release 页面查看", goos, goarch)
	case checksum == nil || res.ChecksumURL == "":
		res.CanSelfUpdate = false
		res.CantUpdateReason = "该版本缺少 SHA256SUMS.txt 校验文件，已禁止自动覆盖，请前往 Release 页面手动核验下载"
	default:
		res.CanSelfUpdate = true
	}

	return res, nil
}

// Apply 下载更新包、对照 SHA256SUMS.txt 强制校验摘要，并原子替换当前可执行文件。
func Apply(ctx context.Context, opts ApplyOptions) (*ApplyResult, error) {
	if opts.Check == nil {
		return nil, errors.New("缺少版本检查结果")
	}
	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(opts.GOARCH)
	if goarch == "" {
		goarch = runtime.GOARCH
	}

	if goos == "android" {
		return nil, errors.New("Android 端不支持原地自更新，请前往 GitHub Release 页面下载新版 APK")
	}
	if !opts.Check.CanSelfUpdate {
		reason := strings.TrimSpace(opts.Check.CantUpdateReason)
		if reason == "" {
			reason = "当前环境不支持原地自更新"
		}
		return nil, errors.New(reason)
	}
	if opts.Check.AssetName == "" || sanitizeHTTPURL(opts.Check.AssetURL) == "" {
		return nil, errors.New("更新包下载地址缺失或无效")
	}
	if sanitizeHTTPURL(opts.Check.ChecksumURL) == "" {
		return nil, errors.New("缺少 SHA256SUMS.txt 校验文件地址，拒绝无校验更新")
	}

	exePath, err := resolveExecutablePath(opts.ExePath)
	if err != nil {
		return nil, err
	}
	if ok, reason := CanSelfUpdatePath(exePath, goos); !ok {
		return nil, errors.New(reason)
	}

	report := func(stage string, pct int) {
		if opts.OnProgress != nil {
			opts.OnProgress(stage, pct)
		}
	}

	client, err := newHTTPClient(opts.Proxy)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()

	// 1. 拉取并解析 SHA256SUMS.txt
	report("正在获取 SHA256SUMS.txt 校验清单…", 5)
	sumsText, err := downloadSmallText(ctx, client, opts.Check.ChecksumURL, opts.Check.CurrentVersion, maxChecksumBytes)
	if err != nil {
		return nil, fmt.Errorf("下载 SHA256SUMS.txt 失败: %w", err)
	}
	sums := ParseSHA256Sums(sumsText)
	expectedHash, ok := sums[opts.Check.AssetName]
	if !ok {
		return nil, fmt.Errorf("SHA256SUMS.txt 中未找到 %s 的校验值，已中止更新", opts.Check.AssetName)
	}

	// 2. 在程序同目录流式下载（保证同文件系统原子 rename）并边写边算 SHA-256
	exeDir := filepath.Dir(exePath)
	dlFile, err := os.CreateTemp(exeDir, ".nekospeed-dl-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("创建临时下载文件失败: %w", err)
	}
	dlPath := dlFile.Name()
	dlFileClosed := false
	cleanupDL := func() {
		if !dlFileClosed {
			_ = dlFile.Close()
			dlFileClosed = true
		}
		_ = os.Remove(dlPath)
	}
	defer cleanupDL()

	report("正在下载更新包…", 10)
	actualHash, err := downloadAndHash(ctx, client, opts.Check.AssetURL, opts.Check.CurrentVersion, opts.Check.AssetSize, dlFile, func(pct int, written, total int64, bps float64) {
		scaled := 10
		if pct > 0 {
			scaled = 10 + (pct*70)/100
		}
		if scaled > 80 {
			scaled = 80
		}
		report(formatDownloadProgress(pct, written, total, bps), scaled)
	})
	if closeErr := dlFile.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	dlFileClosed = true
	if err != nil {
		return nil, err
	}

	// 3. 强制比对 SHA-256
	report("正在校验 SHA-256 摘要…", 85)
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(actualHash)), []byte(strings.ToLower(expectedHash))) != 1 {
		return nil, fmt.Errorf("SHA-256 校验失败（期望 %s，实际 %s），已丢弃下载文件", expectedHash, actualHash)
	}

	// 4. 准备待替换二进制（Windows 优先从 .zip 安全解压，兼容直接 .exe；Linux/macOS 从 .tar.gz 安全解包）
	report("正在准备替换新版本…", 90)
	stagedPath := exePath + ".new"
	_ = os.Remove(stagedPath)
	stagedCommitted := false
	defer func() {
		if !stagedCommitted {
			_ = os.Remove(stagedPath)
		}
	}()

	lowerAsset := strings.ToLower(opts.Check.AssetName)
	switch {
	case strings.HasSuffix(lowerAsset, ".tar.gz"):
		targetBinName := fmt.Sprintf("nekospeed-%s-%s", goos, goarch)
		if err := extractBinaryFromTarGz(dlPath, targetBinName, stagedPath); err != nil {
			return nil, fmt.Errorf("解包更新文件失败: %w", err)
		}
	case strings.HasSuffix(lowerAsset, ".zip"):
		targetBinName := fmt.Sprintf("nekospeed-%s-%s", goos, goarch)
		if goos == "windows" {
			targetBinName += ".exe"
		}
		if err := extractBinaryFromZip(dlPath, targetBinName, stagedPath); err != nil {
			return nil, fmt.Errorf("解压更新文件失败: %w", err)
		}
	default:
		if err := os.Rename(dlPath, stagedPath); err != nil {
			return nil, fmt.Errorf("准备新版本文件失败: %w", err)
		}
	}
	if goos != "windows" {
		if err := os.Chmod(stagedPath, 0o755); err != nil {
			return nil, fmt.Errorf("设置可执行权限失败: %w", err)
		}
	}

	// 5. 原子替换目标二进制
	report("正在原子替换程序文件…", 95)
	var backupPath string
	if goos == "windows" {
		oldPath := exePath + ".old"
		_ = os.Remove(oldPath)
		if err := os.Rename(exePath, oldPath); err != nil {
			return nil, fmt.Errorf("备份当前程序失败（请确认没有其他进程占用或权限不足）: %w", err)
		}
		if err := os.Rename(stagedPath, exePath); err != nil {
			_ = os.Rename(oldPath, exePath)
			return nil, fmt.Errorf("写入新版本程序失败（已自动回滚原文件）: %w", err)
		}
		stagedCommitted = true
		backupPath = oldPath
	} else {
		if err := os.Rename(stagedPath, exePath); err != nil {
			return nil, fmt.Errorf("替换可执行文件失败: %w", err)
		}
		stagedCommitted = true
	}

	report("更新完成，重启程序后生效", 100)
	return &ApplyResult{
		OldVersion:      opts.Check.CurrentVersion,
		NewVersion:      opts.Check.LatestVersion,
		ExePath:         exePath,
		BackupPath:      backupPath,
		SHA256:          actualHash,
		RestartRequired: true,
	}, nil
}

// SelectAsset 根据目标系统与架构从 Release 附件列表中选出安装包与 SHA256SUMS.txt。
func SelectAsset(tag, goos, goarch string, assets []ReleaseAsset) (*ReleaseAsset, *ReleaseAsset) {
	var checksum *ReleaseAsset
	for i := range assets {
		if assets[i].Name == "SHA256SUMS.txt" {
			checksum = &assets[i]
			break
		}
	}
	if checksum == nil {
		for i := range assets {
			if strings.EqualFold(assets[i].Name, "SHA256SUMS.txt") {
				checksum = &assets[i]
				break
			}
		}
	}

	var wantedNames []string
	var fallbackSuffix string
	var secondaryNames []string
	switch goos {
	case "windows":
		if tag != "" {
			wantedNames = []string{fmt.Sprintf("nekospeed_%s_windows-%s.zip", tag, goarch)}
		}
		fallbackSuffix = fmt.Sprintf("_windows-%s.zip", goarch)
		secondaryNames = []string{fmt.Sprintf("nekospeed-windows-%s.exe", goarch)}
	case "linux", "darwin":
		if tag != "" {
			wantedNames = []string{fmt.Sprintf("nekospeed_%s_%s-%s.tar.gz", tag, goos, goarch)}
		}
		fallbackSuffix = fmt.Sprintf("_%s-%s.tar.gz", goos, goarch)
	case "android":
		if tag != "" {
			wantedNames = []string{fmt.Sprintf("nekospeed_%s_android-%s.apk", tag, goarch)}
		}
		fallbackSuffix = fmt.Sprintf("_android-%s.apk", goarch)
	}

	for _, name := range wantedNames {
		for i := range assets {
			if assets[i].Name == name {
				return &assets[i], checksum
			}
		}
	}
	if fallbackSuffix != "" {
		for i := range assets {
			if strings.HasPrefix(assets[i].Name, "nekospeed_") && strings.HasSuffix(assets[i].Name, fallbackSuffix) {
				return &assets[i], checksum
			}
		}
	}
	for _, name := range secondaryNames {
		for i := range assets {
			if assets[i].Name == name {
				return &assets[i], checksum
			}
		}
	}
	return nil, checksum
}

// CanSelfUpdatePath 检查当前运行平台与可执行文件路径是否支持安全原地更新。
func CanSelfUpdatePath(exePath, goos string) (bool, string) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "android" {
		return false, "Android 端请前往 GitHub Release 页面下载新版 APK 安装"
	}
	if goos != "windows" && goos != "linux" && goos != "darwin" {
		return false, fmt.Sprintf("当前系统 (%s) 暂不支持自动替换，请前往 Release 页面手动下载", goos)
	}

	resolved, err := resolveExecutablePath(exePath)
	if err != nil {
		return false, "无法定位当前可执行文件路径，请前往 Release 页面手动下载"
	}
	if isTempExeFn(resolved) {
		return false, "当前以开发/临时二进制模式运行，请使用正式发布版本或前往 Release 下载"
	}
	dir := filepath.Dir(resolved)
	probe, err := os.CreateTemp(dir, ".nekospeed-update-probe-*")
	if err != nil {
		return false, "程序所在目录无写入权限，请调整目录权限或前往 Release 手动替换"
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)
	return true, ""
}

// ParseSHA256Sums 解析 sha256sum 文本输出（支持标准双空格与二进制星号格式）。
func ParseSHA256Sums(content string) map[string]string {
	out := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexAny(line, " \t")
		if idx <= 0 {
			continue
		}
		sum := strings.ToLower(strings.TrimSpace(line[:idx]))
		if len(sum) != 64 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		name := strings.TrimSpace(line[idx:])
		name = strings.TrimPrefix(name, "*")
		name = strings.TrimPrefix(name, "./")
		name = strings.TrimPrefix(name, `.\\`)
		name = path.Base(strings.ReplaceAll(name, `\`, "/"))
		if name == "" || name == "." || name == "/" {
			continue
		}
		out[name] = sum
	}
	return out
}

type parsedDateTag struct {
	year, month, day int
	hasCore          bool
	core             [3]int
	suffix           string
}

func parseDateTag(v string) (parsedDateTag, bool) {
	m := dateTagRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return parsedDateTag{}, false
	}
	y, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	d, _ := strconv.Atoi(m[3])
	p := parsedDateTag{year: y, month: mo, day: d, suffix: strings.TrimSpace(m[7])}
	if m[4] != "" {
		p.hasCore = true
		p.core[0], _ = strconv.Atoi(m[4])
		p.core[1], _ = strconv.Atoi(m[5])
		p.core[2], _ = strconv.Atoi(m[6])
	}
	return p, true
}

type parsedSemver struct {
	nums   [3]int
	suffix string
}

func parseSemver(v string) (parsedSemver, bool) {
	m := semverRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return parsedSemver{}, false
	}
	var p parsedSemver
	p.nums[0], _ = strconv.Atoi(m[1])
	p.nums[1], _ = strconv.Atoi(m[2])
	p.nums[2], _ = strconv.Atoi(m[3])
	p.suffix = strings.TrimSpace(m[4])
	return p, true
}

func compareIntSlices(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

// IsNewer 判断 latest 是否比 current 更新。
// 支持 NekoSpeed 发布标签（vYYYY.MM.DD-vX.Y.Z[-sha]）、标准 semver 与开发态默认版本（0.1.0/main/dev）。
func IsNewer(current, latest string) bool {
	cur := strings.TrimSpace(current)
	lat := strings.TrimSpace(latest)
	if lat == "" || strings.EqualFold(lat, "geoip-latest") {
		return false
	}
	if cur == lat {
		return false
	}

	latDate, latIsDate := parseDateTag(lat)
	curDate, curIsDate := parseDateTag(cur)
	if latIsDate {
		if !curIsDate {
			return true
		}
		if cmp := compareIntSlices([]int{curDate.year, curDate.month, curDate.day}, []int{latDate.year, latDate.month, latDate.day}); cmp != 0 {
			return cmp < 0
		}
		if curDate.hasCore && latDate.hasCore {
			if cmp := compareIntSlices(curDate.core[:], latDate.core[:]); cmp != 0 {
				return cmp < 0
			}
		} else if !curDate.hasCore && latDate.hasCore {
			return true
		} else if curDate.hasCore && !latDate.hasCore {
			return false
		}
		// 相同日期与核心版本时：若 latest 带同日热修后缀（如 -f2d4be3）且与当前不同，视为更新；
		// 避免将已带热修后缀的本地版本反向降级到无后缀同日版。
		if latDate.suffix != "" && curDate.suffix != latDate.suffix {
			return true
		}
		return false
	}

	latSem, latIsSem := parseSemver(lat)
	curSem, curIsSem := parseSemver(cur)
	if latIsSem && curIsSem {
		if cmp := compareIntSlices(curSem.nums[:], latSem.nums[:]); cmp != 0 {
			return cmp < 0
		}
		if curSem.suffix != "" && latSem.suffix == "" {
			return true
		}
		return false
	}

	switch strings.ToLower(cur) {
	case "", "0.1.0", "dev", "main", "master":
		return true
	default:
		return false
	}
}

// CleanupOldBinary 在进程启动时尽力清理上次 Windows 自更新遗留的 .old / .new 文件。
func CleanupOldBinary() {
	exe, err := resolveExecutablePath("")
	if err != nil || exe == "" {
		return
	}
	CleanupOldBinaryAt(exe)
}

// CleanupOldBinaryAt 清理指定可执行文件对应的 .old 与 .new 残留文件。
func CleanupOldBinaryAt(exePath string) {
	if strings.TrimSpace(exePath) == "" {
		return
	}
	_ = os.Remove(exePath + ".new")
	oldPath := exePath + ".old"
	if err := os.Remove(oldPath); err != nil && !errors.Is(err, os.ErrNotExist) && runtime.GOOS == "windows" {
		// 刚重启时父进程可能仍在退出释放文件锁，短暂异步重试即可无感清理。
		go func(p string) {
			for i := 0; i < 6; i++ {
				time.Sleep(400 * time.Millisecond)
				if err := os.Remove(p); err == nil || errors.Is(err, os.ErrNotExist) {
					return
				}
			}
		}(oldPath)
	}
}

// RestartSelf 使用替换后的可执行文件以相同参数拉起新进程，并可附加环境变量（如 NEKOSPEED_NO_BROWSER=1）。
func RestartSelf(exePath string, args []string, extraEnv []string) error {
	resolved, err := resolveExecutablePath(exePath)
	if err != nil {
		return err
	}
	cmd := exec.Command(resolved, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = mergeEnv(os.Environ(), extraEnv)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动新版本进程失败: %w", err)
	}
	return nil
}

func mergeEnv(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	overrides := make(map[string]struct{}, len(extra))
	for _, kv := range extra {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			k := kv[:idx]
			if runtime.GOOS == "windows" {
				k = strings.ToUpper(k)
			}
			overrides[k] = struct{}{}
		}
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			k := kv[:idx]
			if runtime.GOOS == "windows" {
				k = strings.ToUpper(k)
			}
			if _, drop := overrides[k]; drop {
				continue
			}
		}
		out = append(out, kv)
	}
	out = append(out, extra...)
	return out
}

func resolveExecutablePath(override string) (string, error) {
	p := strings.TrimSpace(override)
	if p == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("获取当前程序路径失败: %w", err)
		}
		p = exe
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != "" {
		p = resolved
	}
	return filepath.Clean(p), nil
}

func isTempOrTestExe(exe string) bool {
	if exe == "" {
		return false
	}
	lower := strings.ToLower(filepath.Clean(exe))
	if strings.HasSuffix(lower, ".test.exe") || strings.HasSuffix(lower, ".test") {
		return true
	}
	if strings.Contains(lower, string(filepath.Separator)+"go-build") || strings.Contains(lower, "/go-build") {
		return true
	}
	tmpDir := filepath.Clean(os.TempDir())
	if tmpDir != "" && tmpDir != "." {
		lowerTmp := strings.ToLower(tmpDir)
		if lower == lowerTmp || strings.HasPrefix(lower, lowerTmp+string(filepath.Separator)) {
			return true
		}
		if resolvedTmp, err := filepath.EvalSymlinks(tmpDir); err == nil {
			lowerResolved := strings.ToLower(filepath.Clean(resolvedTmp))
			if lower == lowerResolved || strings.HasPrefix(lower, lowerResolved+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

func newHTTPClient(proxyStr string) (*http.Client, error) {
	proxyFn := http.ProxyFromEnvironment
	proxyStr = strings.TrimSpace(proxyStr)
	if proxyStr != "" {
		u, err := url.Parse(proxyStr)
		if err != nil {
			return nil, fmt.Errorf("解析代理地址 %q 失败: %w", proxyStr, err)
		}
		switch u.Scheme {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, fmt.Errorf("不支持的代理协议 %q（支持 http/https/socks5）", u.Scheme)
		}
		proxyFn = http.ProxyURL(u)
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy: proxyFn,
		},
	}, nil
}

func downloadSmallText(ctx context.Context, client *http.Client, rawURL, ver string, maxBytes int64) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent(ver))

	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New(sanitizeErrURL(err, rawURL))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d (%s)", resp.StatusCode, sanitizeURLForError(rawURL))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(raw)) > maxBytes {
		return "", fmt.Errorf("文件体积超过 %d KiB 上限", maxBytes>>10)
	}
	return string(raw), nil
}

func downloadAndHash(ctx context.Context, client *http.Client, rawURL, ver string, expectedSize int64, dst io.Writer, onProgress func(pct int, written, total int64, bps float64)) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("构造下载请求失败: %w", err)
	}
	req.Header.Set("User-Agent", userAgent(ver))

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("下载更新包失败: %s", sanitizeErrURL(err, rawURL))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载更新包返回 HTTP %d (%s)", resp.StatusCode, sanitizeURLForError(rawURL))
	}

	total := resp.ContentLength
	if total <= 0 && expectedSize > 0 {
		total = expectedSize
	}

	hasher := sha256.New()
	mw := io.MultiWriter(dst, hasher)
	lr := io.LimitReader(resp.Body, maxAssetBytes+1)

	buf := make([]byte, 128*1024)
	var written int64
	start := time.Now()
	var lastReport time.Time
	lastPct := -1
	for {
		n, rerr := lr.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxAssetBytes {
				return "", fmt.Errorf("更新包体积超过 %d MiB 上限", maxAssetBytes>>20)
			}
			if _, werr := mw.Write(buf[:n]); werr != nil {
				return "", fmt.Errorf("写入临时文件失败: %w", werr)
			}
			if onProgress != nil {
				now := time.Now()
				pct := -1
				if total > 0 {
					pct = int((written * 100) / total)
					if pct > 100 {
						pct = 100
					}
				}
				due := lastReport.IsZero() ||
					pct == 100 ||
					now.Sub(lastReport) >= 350*time.Millisecond ||
					(pct >= 0 && pct-lastPct >= 3 && now.Sub(lastReport) >= 150*time.Millisecond)
				if due {
					var bps float64
					if elapsed := now.Sub(start).Seconds(); elapsed >= 0.05 {
						bps = float64(written) / elapsed
					}
					lastReport = now
					if pct >= 0 {
						lastPct = pct
					}
					onProgress(pct, written, total, bps)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("下载中断: %w", rerr)
		}
	}
	if written == 0 {
		return "", errors.New("下载的更新包为空")
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func formatDownloadProgress(pct int, written, total int64, bps float64) string {
	var detail string
	if total > 0 {
		detail = fmt.Sprintf("%s / %s", formatSizeBytes(written), formatSizeBytes(total))
	} else {
		detail = formatSizeBytes(written)
	}
	if bps > 0 {
		detail += " · " + formatSpeedBytes(bps)
	}
	if pct >= 0 {
		return fmt.Sprintf("正在下载更新包 %d%%（%s）", pct, detail)
	}
	return fmt.Sprintf("正在下载更新包（%s）", detail)
}

func formatSizeBytes(b int64) string {
	if b >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	}
	if b >= 1<<10 {
		return fmt.Sprintf("%.0f KB", float64(b)/(1<<10))
	}
	return fmt.Sprintf("%d B", b)
}

func formatSpeedBytes(bps float64) string {
	if bps >= 1<<20 {
		return fmt.Sprintf("%.1f MB/s", bps/(1<<20))
	}
	return fmt.Sprintf("%.0f KB/s", bps/(1<<10))
}

func extractBinaryFromZip(archivePath, targetBinName, dstPath string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("打开 zip 归档失败: %w", err)
	}
	defer zr.Close()

	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() || zf.Mode()&os.ModeSymlink != 0 {
			continue
		}
		rawName := strings.ReplaceAll(zf.Name, `\`, "/")
		if strings.HasPrefix(rawName, "/") || strings.Contains(rawName, ":") {
			return fmt.Errorf("归档包含非法路径条目: %q", zf.Name)
		}
		cleanName := path.Clean(rawName)
		if cleanName == ".." || strings.HasPrefix(cleanName, "../") || strings.Contains(cleanName, "/../") {
			return fmt.Errorf("归档包含路径穿越条目: %q", zf.Name)
		}
		segs := strings.Split(cleanName, "/")
		if len(segs) > 2 || segs[len(segs)-1] != targetBinName {
			continue
		}

		rc, err := zf.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			_ = rc.Close()
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, maxAssetBytes+1))
		closeOutErr := out.Close()
		closeInErr := rc.Close()
		if copyErr != nil {
			_ = os.Remove(dstPath)
			return copyErr
		}
		if closeOutErr != nil {
			_ = os.Remove(dstPath)
			return closeOutErr
		}
		if closeInErr != nil {
			_ = os.Remove(dstPath)
			return closeInErr
		}
		if n == 0 || n > maxAssetBytes {
			_ = os.Remove(dstPath)
			return fmt.Errorf("解压后的二进制体积异常 (%d 字节)", n)
		}
		return nil
	}
	return fmt.Errorf("压缩包中未找到目标可执行文件 %s", targetBinName)
}

func extractBinaryFromTarGz(archivePath, targetBinName, dstPath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("gzip 解压失败: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 tar 归档失败: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		rawName := strings.ReplaceAll(hdr.Name, `\`, "/")
		if strings.HasPrefix(rawName, "/") {
			return fmt.Errorf("归档包含非法绝对路径条目: %q", hdr.Name)
		}
		cleanName := path.Clean(rawName)
		if cleanName == ".." || strings.HasPrefix(cleanName, "../") || strings.Contains(cleanName, "/../") {
			return fmt.Errorf("归档包含路径穿越条目: %q", hdr.Name)
		}
		segs := strings.Split(cleanName, "/")
		if len(segs) > 2 || segs[len(segs)-1] != targetBinName {
			continue
		}

		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(tr, maxAssetBytes+1))
		closeErr := out.Close()
		if copyErr != nil {
			_ = os.Remove(dstPath)
			return copyErr
		}
		if closeErr != nil {
			_ = os.Remove(dstPath)
			return closeErr
		}
		if n == 0 || n > maxAssetBytes {
			_ = os.Remove(dstPath)
			return fmt.Errorf("解包后的二进制体积异常 (%d 字节)", n)
		}
		return nil
	}
	return fmt.Errorf("压缩包中未找到目标可执行文件 %s", targetBinName)
}

func summarizeReleaseNotes(body string, maxRunes int) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	var kept []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		kept = append(kept, line)
		if len(kept) >= 6 {
			break
		}
	}
	joined := strings.Join(kept, "\n")
	runes := []rune(joined)
	if len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes])) + "…"
	}
	return joined
}

func userAgent(ver string) string {
	if ver == "" {
		return "NekoSpeed/dev"
	}
	return "NekoSpeed/" + ver
}

func sanitizeHTTPURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "http":
		return u.String()
	default:
		return ""
	}
}

func sanitizeURLForError(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "(invalid-url)"
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.User = nil
	return u.String()
}

func sanitizeErrURL(err error, rawURL string) string {
	msg := err.Error()
	u, parseErr := url.Parse(rawURL)
	if parseErr == nil && u.RawQuery != "" {
		msg = strings.ReplaceAll(msg, u.RawQuery, "***")
	}
	return msg
}
