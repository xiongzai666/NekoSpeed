package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsNewer(t *testing.T) {
	cases := []struct {
		cur  string
		lat  string
		want bool
	}{
		{"0.1.0", "v2026.12.28-v1.19.36", true},
		{"main", "v2026.12.28-v1.19.36", true},
		{"", "v2026.12.28-v1.19.36", true},
		{"v2026.11.24-v1.19.34", "v2026.12.28-v1.19.36", true},
		{"v2026.11.24-v1.19.34", "v2026.11.24-v1.19.34-f2d4be3", true},
		{"v2026.11.24-v1.19.34-f2d4be3", "v2026.11.24-v1.19.34", false},
		{"v2026.11.24-v1.19.34-f2d4be3", "v2026.12.28-v1.19.36", true},
		{"v2026.12.28-v1.19.36", "v2026.12.28-v1.19.36", false},
		{"v2026.12.29-v1.19.36", "v2026.12.28-v1.19.36", false},
		{"v2026.12.28-v1.19.36", "v2026.12.28-v1.19.37", true},
		{"v2026.12.28-v1.19.37", "v2026.12.28-v1.19.36", false},
		{"v2026.12.28-v1.19.36", "geoip-latest", false},
		{"v1.2.3", "v1.2.4", true},
		{"v1.2.4", "v1.2.3", false},
		{"v1.2.4-rc1", "v1.2.4", true},
	}
	for _, tc := range cases {
		if got := IsNewer(tc.cur, tc.lat); got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.cur, tc.lat, got, tc.want)
		}
	}
}

func TestParseSHA256Sums(t *testing.T) {
	h1 := strings.Repeat("a", 64)
	h2 := strings.Repeat("B", 64)
	raw := strings.Join([]string{
		"# comment",
		h1 + "  nekospeed-windows-amd64.exe",
		h2 + " *./nekospeed_v2026.12.28-v1.19.36_linux-amd64.tar.gz",
		"not-a-hash  broken.bin",
		"",
	}, "\n")
	sums := ParseSHA256Sums(raw)
	if sums["nekospeed-windows-amd64.exe"] != h1 {
		t.Fatalf("windows hash mismatch: %+v", sums)
	}
	if sums["nekospeed_v2026.12.28-v1.19.36_linux-amd64.tar.gz"] != strings.ToLower(h2) {
		t.Fatalf("linux hash mismatch: %+v", sums)
	}
	if _, ok := sums["broken.bin"]; ok {
		t.Fatalf("invalid hash line should be ignored")
	}
}

func TestSelectAssetPlatforms(t *testing.T) {
	tag := "v2026.12.28-v1.19.36"
	assets := []ReleaseAsset{
		{Name: "nekospeed-windows-amd64.exe", BrowserDownloadURL: "https://example.test/win.exe"},
		{Name: "nekospeed_" + tag + "_windows-amd64.zip", BrowserDownloadURL: "https://example.test/win.zip"},
		{Name: "nekospeed_" + tag + "_linux-arm64.tar.gz", BrowserDownloadURL: "https://example.test/linux.tar.gz"},
		{Name: "nekospeed_" + tag + "_darwin-arm64.tar.gz", BrowserDownloadURL: "https://example.test/darwin.tar.gz"},
		{Name: "nekospeed_" + tag + "_android-arm64.apk", BrowserDownloadURL: "https://example.test/android.apk"},
		{Name: "SHA256SUMS.txt", BrowserDownloadURL: "https://example.test/SHA256SUMS.txt"},
	}

	win, cs := SelectAsset(tag, "windows", "amd64", assets)
	if win == nil || win.Name != "nekospeed_"+tag+"_windows-amd64.zip" || cs == nil {
		t.Fatalf("windows selection should prefer zip: asset=%v cs=%v", win, cs)
	}
	winFallback, _ := SelectAsset(tag, "windows", "amd64", []ReleaseAsset{
		{Name: "nekospeed-windows-amd64.exe", BrowserDownloadURL: "https://example.test/win.exe"},
		{Name: "SHA256SUMS.txt", BrowserDownloadURL: "https://example.test/SHA256SUMS.txt"},
	})
	if winFallback == nil || winFallback.Name != "nekospeed-windows-amd64.exe" {
		t.Fatalf("windows selection should fall back to raw exe: %v", winFallback)
	}
	lin, _ := SelectAsset(tag, "linux", "arm64", assets)
	if lin == nil || lin.Name != "nekospeed_"+tag+"_linux-arm64.tar.gz" {
		t.Fatalf("linux selection failed: %v", lin)
	}
	mac, _ := SelectAsset(tag, "darwin", "arm64", assets)
	if mac == nil || mac.Name != "nekospeed_"+tag+"_darwin-arm64.tar.gz" {
		t.Fatalf("darwin selection failed: %v", mac)
	}
	and, _ := SelectAsset(tag, "android", "arm64", assets)
	if and == nil || and.Name != "nekospeed_"+tag+"_android-arm64.apk" {
		t.Fatalf("android selection failed: %v", and)
	}
}

func TestCheckAndApplyWindowsSelfUpdate(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "nekospeed.exe")
	if err := os.WriteFile(exePath, []byte("old-win-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	newBytes := []byte("new-win-binary-v2026.12.28")
	sum := sha256.Sum256(newBytes)
	sumHex := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName:     "v2026.12.28-v1.19.36",
				HTMLURL:     "https://github.com/xiongzai666/NekoSpeed/releases/tag/v2026.12.28-v1.19.36",
				PublishedAt: "2026-12-28T10:00:00Z",
				Body:        "## What's Changed\n- QUIC MTU fix\n- Desktop self-update",
				Assets: []ReleaseAsset{
					{Name: "nekospeed-windows-amd64.exe", Size: int64(len(newBytes)), BrowserDownloadURL: srv.URL + "/nekospeed-windows-amd64.exe"},
					{Name: "SHA256SUMS.txt", Size: 100, BrowserDownloadURL: srv.URL + "/SHA256SUMS.txt"},
				},
			})
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumHex + "  nekospeed-windows-amd64.exe\n"))
		case "/nekospeed-windows-amd64.exe":
			_, _ = w.Write(newBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origAPI := LatestReleaseAPIURL
	origTemp := isTempExeFn
	LatestReleaseAPIURL = srv.URL + "/latest"
	isTempExeFn = func(string) bool { return false }
	t.Cleanup(func() {
		LatestReleaseAPIURL = origAPI
		isTempExeFn = origTemp
	})

	chk, err := Check(context.Background(), CheckOptions{
		CurrentVersion: "v2026.11.24-v1.19.34",
		GOOS:           "windows",
		GOARCH:         "amd64",
		ExePath:        exePath,
	})
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !chk.HasUpdate || !chk.CanSelfUpdate || chk.LatestVersion != "v2026.12.28-v1.19.36" {
		t.Fatalf("unexpected CheckResult: %+v", chk)
	}

	res, err := Apply(context.Background(), ApplyOptions{
		Check:   chk,
		ExePath: exePath,
		GOOS:    "windows",
		GOARCH:  "amd64",
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if res.SHA256 != sumHex || !res.RestartRequired || res.BackupPath != exePath+".old" {
		t.Fatalf("unexpected ApplyResult: %+v", res)
	}

	gotNew, err := os.ReadFile(exePath)
	if err != nil || string(gotNew) != string(newBytes) {
		t.Fatalf("replaced binary content = %q (err=%v), want %q", string(gotNew), err, string(newBytes))
	}
	gotOld, err := os.ReadFile(exePath + ".old")
	if err != nil || string(gotOld) != "old-win-binary" {
		t.Fatalf("backup .old content = %q (err=%v)", string(gotOld), err)
	}

	CleanupOldBinaryAt(exePath)
	if _, err := os.Stat(exePath + ".old"); !os.IsNotExist(err) {
		t.Fatalf("expected .old removed by CleanupOldBinaryAt, err=%v", err)
	}
}

func TestApplyRejectsChecksumMismatch(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "nekospeed.exe")
	if err := os.WriteFile(exePath, []byte("original-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(strings.Repeat("0", 64) + "  nekospeed-windows-amd64.exe\n"))
		case "/nekospeed-windows-amd64.exe":
			_, _ = w.Write([]byte("tampered-binary"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origTemp := isTempExeFn
	isTempExeFn = func(string) bool { return false }
	t.Cleanup(func() { isTempExeFn = origTemp })

	_, err := Apply(context.Background(), ApplyOptions{
		Check: &CheckResult{
			CurrentVersion: "v2026.11.24-v1.19.34",
			LatestVersion:  "v2026.12.28-v1.19.36",
			HasUpdate:      true,
			AssetName:      "nekospeed-windows-amd64.exe",
			AssetURL:       srv.URL + "/nekospeed-windows-amd64.exe",
			ChecksumURL:    srv.URL + "/SHA256SUMS.txt",
			CanSelfUpdate:  true,
		},
		ExePath: exePath,
		GOOS:    "windows",
		GOARCH:  "amd64",
	})
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 error, got: %v", err)
	}

	got, _ := os.ReadFile(exePath)
	if string(got) != "original-binary" {
		t.Fatalf("original binary must remain untouched on checksum failure, got %q", string(got))
	}
}

func makeTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestApplyTarGzExtractAndPathTraversalGuard(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "nekospeed")
	if err := os.WriteFile(exePath, []byte("old-linux-bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	tag := "v2026.12.28-v1.19.36"
	assetName := "nekospeed_" + tag + "_linux-amd64.tar.gz"
	tarBytes := makeTarGz(t, map[string][]byte{
		"nekospeed_" + tag + "_linux-amd64/README.md":            []byte("readme"),
		"nekospeed_" + tag + "_linux-amd64/nekospeed-linux-amd64": []byte("new-linux-elf-payload"),
	})
	sum := sha256.Sum256(tarBytes)
	sumHex := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumHex + "  " + assetName + "\n"))
		case "/" + assetName:
			_, _ = w.Write(tarBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origTemp := isTempExeFn
	isTempExeFn = func(string) bool { return false }
	t.Cleanup(func() { isTempExeFn = origTemp })

	res, err := Apply(context.Background(), ApplyOptions{
		Check: &CheckResult{
			CurrentVersion: "v2026.11.24-v1.19.34",
			LatestVersion:  tag,
			HasUpdate:      true,
			AssetName:      assetName,
			AssetURL:       srv.URL + "/" + assetName,
			ChecksumURL:    srv.URL + "/SHA256SUMS.txt",
			CanSelfUpdate:  true,
		},
		ExePath: exePath,
		GOOS:    "linux",
		GOARCH:  "amd64",
	})
	if err != nil {
		t.Fatalf("linux tar.gz Apply failed: %v", err)
	}
	if res.SHA256 != sumHex {
		t.Fatalf("unexpected sha256: %+v", res)
	}
	got, _ := os.ReadFile(exePath)
	if string(got) != "new-linux-elf-payload" {
		t.Fatalf("unexpected extracted content: %q", string(got))
	}

	// Path traversal archive must be rejected
	evilArchive := filepath.Join(dir, "evil.tar.gz")
	evilBytes := makeTarGz(t, map[string][]byte{
		"../nekospeed-linux-amd64": []byte("evil"),
	})
	if err := os.WriteFile(evilArchive, evilBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := extractBinaryFromTarGz(evilArchive, "nekospeed-linux-amd64", filepath.Join(dir, "out.bin")); err == nil {
		t.Fatalf("expected path traversal archive to fail")
	}
}

func makeZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestApplyWindowsZipExtractAndPathTraversalGuard(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "nekospeed.exe")
	if err := os.WriteFile(exePath, []byte("old-win-exe"), 0o755); err != nil {
		t.Fatal(err)
	}

	tag := "v2026.12.28-v1.19.36"
	assetName := "nekospeed_" + tag + "_windows-amd64.zip"
	zipBytes := makeZip(t, map[string][]byte{
		"nekospeed_" + tag + "_windows-amd64/README.md":                  []byte("readme"),
		"nekospeed_" + tag + "_windows-amd64/nekospeed-windows-amd64.exe": []byte("new-win-zip-exe-payload"),
	})
	sum := sha256.Sum256(zipBytes)
	sumHex := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sumHex + "  " + assetName + "\n"))
		case "/" + assetName:
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origTemp := isTempExeFn
	isTempExeFn = func(string) bool { return false }
	t.Cleanup(func() { isTempExeFn = origTemp })

	var sawProgress bool
	res, err := Apply(context.Background(), ApplyOptions{
		Check: &CheckResult{
			CurrentVersion: "v2026.11.24-v1.19.34",
			LatestVersion:  tag,
			HasUpdate:      true,
			AssetName:      assetName,
			AssetURL:       srv.URL + "/" + assetName,
			AssetSize:      int64(len(zipBytes)),
			ChecksumURL:    srv.URL + "/SHA256SUMS.txt",
			CanSelfUpdate:  true,
		},
		ExePath: exePath,
		GOOS:    "windows",
		GOARCH:  "amd64",
		OnProgress: func(stage string, pct int) {
			if strings.Contains(stage, "/") {
				sawProgress = true
			}
		},
	})
	if err != nil {
		t.Fatalf("windows zip Apply failed: %v", err)
	}
	if res.SHA256 != sumHex || res.BackupPath != exePath+".old" {
		t.Fatalf("unexpected ApplyResult: %+v", res)
	}
	if !sawProgress {
		t.Fatalf("expected download progress stage with written/total size")
	}
	got, _ := os.ReadFile(exePath)
	if string(got) != "new-win-zip-exe-payload" {
		t.Fatalf("unexpected extracted exe content: %q", string(got))
	}

	// Path traversal & drive letter entries in zip must be rejected
	for _, badName := range []string{"../nekospeed-windows-amd64.exe", "C:/nekospeed-windows-amd64.exe"} {
		evilZip := filepath.Join(dir, "evil.zip")
		if err := os.WriteFile(evilZip, makeZip(t, map[string][]byte{badName: []byte("evil")}), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := extractBinaryFromZip(evilZip, "nekospeed-windows-amd64.exe", filepath.Join(dir, "out.exe")); err == nil {
			t.Fatalf("expected zip entry %q to fail", badName)
		}
	}

	// Verify progress string formatting with speed
	msg := formatDownloadProgress(50, 8<<20, 16<<20, 2.5*(1<<20))
	if !strings.Contains(msg, "50%") || !strings.Contains(msg, "8.0 MB / 16.0 MB") || !strings.Contains(msg, "2.5 MB/s") {
		t.Fatalf("unexpected formatDownloadProgress output: %q", msg)
	}
}

func TestAndroidDisablesSelfUpdate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(githubRelease{
			TagName: "v2026.12.28-v1.19.36",
			HTMLURL: "https://github.com/xiongzai666/NekoSpeed/releases/tag/v2026.12.28-v1.19.36",
			Assets: []ReleaseAsset{
				{Name: "nekospeed_v2026.12.28-v1.19.36_android-arm64.apk", Size: 29000000, BrowserDownloadURL: "https://example.test/app.apk"},
				{Name: "SHA256SUMS.txt", Size: 100, BrowserDownloadURL: "https://example.test/SHA256SUMS.txt"},
			},
		})
	}))
	defer srv.Close()

	origAPI := LatestReleaseAPIURL
	LatestReleaseAPIURL = srv.URL
	t.Cleanup(func() { LatestReleaseAPIURL = origAPI })

	chk, err := Check(context.Background(), CheckOptions{
		CurrentVersion: "v2026.11.24-v1.19.34",
		GOOS:           "android",
		GOARCH:         "arm64",
	})
	if err != nil {
		t.Fatalf("Check android failed: %v", err)
	}
	if !chk.HasUpdate || chk.CanSelfUpdate || !strings.Contains(chk.CantUpdateReason, "Android") {
		t.Fatalf("Android must disable self-update: %+v", chk)
	}
}
