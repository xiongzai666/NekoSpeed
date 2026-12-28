package nodepool

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/mihomo/component/resolver"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/quic-go"
	"github.com/miekg/dns"
	"nekospeed/internal/model"
)

func TestIsFakeIP(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"198.18.0.1", true},
		{"198.19.255.254", true},
		{"127.0.0.1", true},
		{"0.0.0.0", true},
		{"1.1.1.1", false},
		{"198.20.0.1", false},
		{"2001:2::3af", true},
		{"2001:2::1", true},
		{"fc00::1", true},
		{"fd12:3456::1", true},
		{"::1", true},
		{"::", true},
		{"2602:fa4f:B00:50e7:3aed:dfa3:a813:5830", false},
		{"2404:c140:2202::25:d6a", false},
		{"2001:4860:4860::8888", false},
		{"2001:db8::1", false},
		{"not-an-ip", false},
	}
	for _, c := range cases {
		if got := IsFakeIPString(c.ip); got != c.want {
			t.Errorf("IsFakeIPString(%q) = %v, want %v", c.ip, got, c.want)
		}
	}
	if !IsFakeIPAddr(netip.Addr{}) {
		t.Error("zero netip.Addr should be treated as fake/invalid")
	}
}

func TestIsUDPOnlyNode(t *testing.T) {
	if !isUDPOnlyNode(model.Node{Type: "hy2"}) {
		t.Error("hy2 should be UDP-only")
	}
	if !isUDPOnlyNode(model.Node{Type: "vmess", Raw: map[string]any{"type": "tuic"}}) {
		t.Error("raw type tuic should override and be UDP-only")
	}
	if isUDPOnlyNode(model.Node{Type: "vless"}) {
		t.Error("vless should not be UDP-only")
	}
}

func TestRawPort(t *testing.T) {
	cases := []struct {
		raw  map[string]any
		want uint16
	}{
		{nil, 0},
		{map[string]any{"port": 443}, 443},
		{map[string]any{"port": int64(8443)}, 8443},
		{map[string]any{"port": float64(10443)}, 10443},
		{map[string]any{"port": "2053"}, 2053},
		{map[string]any{"port": "bad"}, 0},
	}
	for _, c := range cases {
		if got := rawPort(c.raw); got != c.want {
			t.Errorf("rawPort(%v) = %d, want %d", c.raw, got, c.want)
		}
	}
}

func TestAddrToMetadata(t *testing.T) {
	md, err := addrToMetadata("1.2.3.4:443", C.TCP)
	if err != nil || md.DstIP != netip.MustParseAddr("1.2.3.4") || md.Host != "" || md.DstPort != 443 {
		t.Fatalf("IP metadata = %+v, err=%v", md, err)
	}
	md2, err := addrToMetadata("example.com:8443", C.UDP)
	if err != nil || md2.Host != "example.com" || md2.DstIP.IsValid() || md2.DstPort != 8443 || md2.NetWork != C.UDP {
		t.Fatalf("Host metadata = %+v, err=%v", md2, err)
	}
	if _, err := addrToMetadata("bad-addr", C.TCP); err == nil {
		t.Error("expected error for missing port")
	}
}

func TestProbeIPsPartialPortSuccessAndRanking(t *testing.T) {
	orig := tcpProbeFn
	t.Cleanup(func() { tcpProbeFn = orig })

	ipDead := netip.MustParseAddr("1.1.1.1")
	ipOne := netip.MustParseAddr("2.2.2.2")
	ipBoth := netip.MustParseAddr("3.3.3.3")

	tcpProbeFn = func(_ context.Context, ip netip.Addr, port uint16) bool {
		switch ip {
		case ipBoth:
			return port == 443 || port == 8443
		case ipOne:
			return port == 443
		default:
			return false
		}
	}

	got := probeIPs(context.Background(), []netip.Addr{ipDead, ipOne, ipBoth}, []uint16{443, 8443})
	if len(got) != 2 || got[0] != ipBoth || got[1] != ipOne {
		t.Fatalf("probeIPs = %v, expected [%v %v]", got, ipBoth, ipOne)
	}
}

func TestResetHosts(t *testing.T) {
	t.Cleanup(ResetHosts)
	hv, err := resolver.NewHostValueByIPs([]netip.Addr{netip.MustParseAddr("1.2.3.4")})
	if err != nil {
		t.Fatalf("NewHostValueByIPs: %v", err)
	}
	if err := resolver.DefaultHosts.Insert("stale-node.example.com", hv); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if _, ok := resolver.DefaultHosts.Search("stale-node.example.com", false); !ok {
		t.Fatal("插入后应可命中 DefaultHosts")
	}
	ResetHosts()
	if _, ok := resolver.DefaultHosts.Search("stale-node.example.com", false); ok {
		t.Fatal("ResetHosts 后不应再命中残留条目")
	}
}

type stubCloseProxy struct {
	C.Proxy
	closed bool
	err    error
}

func (s *stubCloseProxy) Close() error {
	s.closed = true
	return s.err
}

func TestProxyDialerClose(t *testing.T) {
	wantErr := errors.New("close boom")
	stub := &stubCloseProxy{err: wantErr}
	var d model.Dialer = &proxyDialer{proxy: stub}
	closer, ok := d.(io.Closer)
	if !ok {
		t.Fatal("*proxyDialer 应实现 io.Closer")
	}
	if err := closer.Close(); !errors.Is(err, wantErr) || !stub.closed {
		t.Fatalf("Close() = %v (closed=%v), want %v", err, stub.closed, wantErr)
	}

	// nil proxy 不应 panic
	if err := (&proxyDialer{}).Close(); err != nil {
		t.Fatalf("空 proxy Close() = %v, want nil", err)
	}

	// 真实 mihomo 解析出的拨号器也应支持 Close
	realDialer, err := NewDialer(model.Node{
		Name: "ss-close-test",
		Raw: map[string]any{
			"name": "ss-close-test", "type": "ss", "server": "127.0.0.1", "port": 8388,
			"cipher": "aes-256-gcm", "password": "pw",
		},
	})
	if err != nil {
		t.Fatalf("NewDialer: %v", err)
	}
	if c, ok := realDialer.(io.Closer); !ok {
		t.Fatal("NewDialer 返回值应实现 io.Closer")
	} else if err := c.Close(); err != nil {
		t.Fatalf("realDialer.Close() = %v", err)
	}
}

func TestSampleIPsAAAAFallbackAndFilterFakeIP(t *testing.T) {
	origDNS, origLookup, origDoH := queryDNSFn, lookupIPFn, queryDoHFn
	t.Cleanup(func() {
		queryDNSFn = origDNS
		lookupIPFn = origLookup
		queryDoHFn = origDoH
	})
	queryDoHFn = func(context.Context, string, string, uint16) []netip.Addr { return nil }

	realV6DNS := netip.MustParseAddr("2606:4700:4700::1111")
	realV6Sys := netip.MustParseAddr("2001:4860:4860::8888")

	queryDNSFn = func(_ context.Context, srv, _ string, qtype uint16) []netip.Addr {
		if qtype == dns.TypeA {
			return nil
		}
		if srv == preflightDNServers[0] {
			return []netip.Addr{
				netip.MustParseAddr("2001:2::1"), // Fake-IPv6 应过滤
				netip.MustParseAddr("fc00::1"),   // ULA Fake-IPv6 应过滤
				realV6DNS,
			}
		}
		return nil
	}
	lookupIPFn = func(_ context.Context, network, _ string) ([]net.IP, error) {
		if network == "ip4" {
			return []net.IP{net.ParseIP("198.18.0.5")}, nil // Fake-IPv4 应过滤，导致 A 为空
		}
		if network == "ip6" {
			return []net.IP{
				net.ParseIP("fd12::1"),
				net.ParseIP("::1"),
				net.ParseIP(realV6Sys.String()),
			}, nil
		}
		return nil, nil
	}

	got := sampleIPs(context.Background(), "v6only.example.com")
	if len(got) != 2 || !slices.Contains(got, realV6DNS) || !slices.Contains(got, realV6Sys) {
		t.Fatalf("sampleIPs IPv6 回退异常: got=%v, want [%v, %v]", got, realV6DNS, realV6Sys)
	}
}

func TestProbeHostSkipsSleepWhenZeroIPs(t *testing.T) {
	origDNS, origLookup, origDoH := queryDNSFn, lookupIPFn, queryDoHFn
	t.Cleanup(func() {
		queryDNSFn = origDNS
		lookupIPFn = origLookup
		queryDoHFn = origDoH
	})

	queryDNSFn = func(context.Context, string, string, uint16) []netip.Addr { return nil }
	lookupIPFn = func(context.Context, string, string) ([]net.IP, error) { return nil, nil }
	queryDoHFn = func(context.Context, string, string, uint16) []netip.Addr { return nil }

	start := time.Now()
	got, dnsOK := probeHost(context.Background(), "nxdomain.example.invalid", map[uint16]struct{}{443: {}})
	elapsed := time.Since(start)
	if len(got) != 0 || dnsOK {
		t.Fatalf("expected nil/dnsOK=false, got %v dnsOK=%v", got, dnsOK)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("零 IP 时不应睡眠 6s，实际耗时 %s", elapsed)
	}
}

func TestPreflightServersIPv6OnlyTCPNodePinned(t *testing.T) {
	origDNS, origLookup, origDoH, origProbe := queryDNSFn, lookupIPFn, queryDoHFn, tcpProbeFn
	t.Cleanup(func() {
		queryDNSFn = origDNS
		lookupIPFn = origLookup
		queryDoHFn = origDoH
		tcpProbeFn = origProbe
		ResetHosts()
	})
	ResetHosts()
	queryDoHFn = func(context.Context, string, string, uint16) []netip.Addr { return nil }

	v6 := netip.MustParseAddr("2606:4700::6810:85e5")
	queryDNSFn = func(_ context.Context, srv, _ string, qtype uint16) []netip.Addr {
		if qtype == dns.TypeAAAA && srv == preflightDNServers[0] {
			return []netip.Addr{v6}
		}
		return nil
	}
	lookupIPFn = func(context.Context, string, string) ([]net.IP, error) { return nil, nil }
	tcpProbeFn = func(_ context.Context, ip netip.Addr, port uint16) bool {
		return ip == v6 && port == 443
	}

	nodes := []model.Node{{
		Name:   "v6-vless",
		Type:   "Vless",
		Server: "v6node.example.com",
		Raw:    map[string]any{"type": "vless", "server": "v6node.example.com", "port": 443},
	}}
	res := PreflightServers(context.Background(), nodes)
	if res.PinnedHosts != 1 || len(res.FailedHosts) != 0 {
		t.Fatalf("IPv6-only 节点预检应钉住，实际 %+v", res)
	}
	hv, ok := resolver.DefaultHosts.Search("v6node.example.com", false)
	if !ok {
		t.Fatal("DefaultHosts 中应存在 v6node.example.com")
	}
	if !slices.Contains(hv.IPs, v6) {
		t.Fatalf("DefaultHosts 钉住的 IPv6 异常: ips=%v", hv.IPs)
	}
}

func collectQUICInitialSizes(proxy C.Proxy) []uint16 {
	var sizes []uint16
	visited := map[uintptr]struct{}{}
	var walk func(v reflect.Value, depth int)
	walk = func(v reflect.Value, depth int) {
		if !v.IsValid() || depth > 3 {
			return
		}
		if v.Kind() == reflect.Interface {
			if !v.IsNil() {
				walk(v.Elem(), depth)
			}
			return
		}
		if v.Type() == quicConfigPtrType {
			if !v.IsNil() {
				var cfg *quic.Config
				if v.CanInterface() {
					cfg, _ = v.Interface().(*quic.Config)
				} else if v.CanAddr() {
					cfg = *(**quic.Config)(v.Addr().UnsafePointer())
				}
				if cfg != nil {
					sizes = append(sizes, cfg.InitialPacketSize)
				}
			}
			return
		}
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return
			}
			ptr := v.Pointer()
			if _, ok := visited[ptr]; ok {
				return
			}
			visited[ptr] = struct{}{}
			elem := v.Elem()
			if elem.Kind() == reflect.Struct && isMihomoPackage(elem.Type().PkgPath()) {
				for i := 0; i < elem.NumField(); i++ {
					walk(elem.Field(i), depth+1)
				}
			}
			return
		}
		if v.Kind() == reflect.Struct && isMihomoPackage(v.Type().PkgPath()) {
			for i := 0; i < v.NumField(); i++ {
				walk(v.Field(i), depth+1)
			}
		}
	}
	if proxy != nil && proxy.Adapter() != nil {
		walk(reflect.ValueOf(proxy.Adapter()), 0)
	}
	return sizes
}

func TestNewDialerPatchesQUICInitialPacketSize(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]any
		want int
	}{
		{
			name: "tuic-v5",
			raw: map[string]any{
				"name": "tuic-test", "type": "tuic", "server": "203.0.113.10", "port": 443,
				"uuid": "11111111-1111-1111-1111-111111111111", "password": "secret",
			},
			want: 1,
		},
		{
			name: "hysteria2",
			raw: map[string]any{
				"name": "hy2-test", "type": "hysteria2", "server": "203.0.113.11", "port": 443,
				"password": "secret",
			},
			want: 1,
		},
		{
			name: "ss-non-quic",
			raw: map[string]any{
				"name": "ss-test", "type": "ss", "server": "203.0.113.12", "port": 8388,
				"cipher": "aes-256-gcm", "password": "secret",
			},
			want: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := NewDialer(model.Node{Name: tc.name, Raw: tc.raw})
			if err != nil {
				t.Fatalf("NewDialer(%s): %v", tc.name, err)
			}
			pd := d.(*proxyDialer)
			defer pd.Close()

			sizes := collectQUICInitialSizes(pd.proxy)
			if len(sizes) != tc.want {
				t.Fatalf("%s 期望找到 %d 个 quic.Config, 实际 %v", tc.name, tc.want, sizes)
			}
			for _, sz := range sizes {
				if sz != DefaultQUICInitialPacketSize {
					t.Fatalf("%s InitialPacketSize = %d, 期望 %d", tc.name, sz, DefaultQUICInitialPacketSize)
				}
			}
			// 幂等性：已设置为 1200 后再次调用不应重复计数或覆盖
			if n := patchQUICInitialPacketSize(pd.proxy, 1240); n != 0 {
				t.Fatalf("%s 重复 patch 应返回 0, 实际 %d", tc.name, n)
			}
		})
	}
}

func TestQueryDoHDirectAndFakeIPFiltering(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/dns-message" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read err", http.StatusBadRequest)
			return
		}
		reqMsg := new(dns.Msg)
		if err := reqMsg.Unpack(body); err != nil || len(reqMsg.Question) == 0 {
			http.Error(w, "bad dns", http.StatusBadRequest)
			return
		}
		respMsg := new(dns.Msg)
		respMsg.SetReply(reqMsg)
		qname := reqMsg.Question[0].Name
		respMsg.Answer = []dns.RR{
			&dns.A{Hdr: dns.RR_Header{Name: qname, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.ParseIP("198.18.0.9")},
			&dns.A{Hdr: dns.RR_Header{Name: qname, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.ParseIP("203.0.113.42")},
		}
		wire, err := respMsg.Pack()
		if err != nil {
			http.Error(w, "pack err", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(wire)
	}))
	defer srv.Close()

	origClient := dohHTTPClientOverride
	dohHTTPClientOverride = srv.Client()
	t.Cleanup(func() { dohHTTPClientOverride = origClient })

	ips := queryDoHDirect(context.Background(), srv.URL+"/dns-query", "doh.example.com", dns.TypeA)
	want := netip.MustParseAddr("203.0.113.42")
	if len(ips) != 1 || ips[0] != want {
		t.Fatalf("queryDoHDirect = %v, want [%v] (应过滤 198.18.0.9)", ips, want)
	}
}

func TestSampleIPsDoHFallbackWhenPort53Blocked(t *testing.T) {
	origDNS, origLookup, origDoH := queryDNSFn, lookupIPFn, queryDoHFn
	t.Cleanup(func() {
		queryDNSFn = origDNS
		lookupIPFn = origLookup
		queryDoHFn = origDoH
	})

	realIP := netip.MustParseAddr("203.0.113.88")
	queryDNSFn = func(context.Context, string, string, uint16) []netip.Addr { return nil }
	lookupIPFn = func(_ context.Context, network, _ string) ([]net.IP, error) {
		if network == "ip4" {
			return []net.IP{net.ParseIP("198.18.0.5")}, nil // TUN Fake-IP
		}
		return nil, nil
	}
	queryDoHFn = func(_ context.Context, ep, _ string, qtype uint16) []netip.Addr {
		if qtype == dns.TypeA && ep == preflightDoHEndpoints[0] {
			return []netip.Addr{netip.MustParseAddr("198.18.0.12"), realIP}
		}
		return nil
	}

	got := sampleIPs(context.Background(), "cos-cdn-k.example.com")
	if len(got) != 1 || got[0] != realIP {
		t.Fatalf("53 端口不可达且系统为 Fake-IP 时应回退 DoH, got=%v want=[%v]", got, realIP)
	}
}

func TestPreflightServersSeparatesDNSFailureFromUnreachable(t *testing.T) {
	origDNS, origLookup, origDoH, origProbe := queryDNSFn, lookupIPFn, queryDoHFn, tcpProbeFn
	t.Cleanup(func() {
		queryDNSFn = origDNS
		lookupIPFn = origLookup
		queryDoHFn = origDoH
		tcpProbeFn = origProbe
		ResetHosts()
	})
	ResetHosts()

	ipDead := netip.MustParseAddr("203.0.113.99")
	queryDNSFn = func(_ context.Context, srv, host string, qtype uint16) []netip.Addr {
		if qtype == dns.TypeA && srv == preflightDNServers[0] && host == "tcp-dead.example.com" {
			return []netip.Addr{ipDead}
		}
		return nil
	}
	lookupIPFn = func(context.Context, string, string) ([]net.IP, error) { return nil, nil }
	queryDoHFn = func(context.Context, string, string, uint16) []netip.Addr { return nil }
	tcpProbeFn = func(context.Context, netip.Addr, uint16) bool { return false }

	// 使用仅测试单轮探活避免 6s 等待：验证 DNSFailedHosts 与 FormatPreflightLog 分类
	nodes := []model.Node{
		{Name: "dns-fail", Type: "vless", Server: "dns-fail.example.invalid", Raw: map[string]any{"type": "vless", "server": "dns-fail.example.invalid", "port": 443}},
	}
	res := PreflightServers(context.Background(), nodes)
	if res.PinnedHosts != 0 || !slices.Equal(res.DNSFailedHosts, []string{"dns-fail.example.invalid"}) || len(res.FailedHosts) != 0 {
		t.Fatalf("DNS 失败应归入 DNSFailedHosts, 实际 %+v", res)
	}

	msg := FormatPreflightLog(PreflightResult{
		PinnedHosts:    0,
		DNSFailedHosts: []string{"dns-fail.example.invalid"},
		FailedHosts:    []string{"tcp-dead.example.com"},
	})
	if !strings.Contains(msg, "1 个域名 DNS 解析失败/均为 Fake-IP") || !strings.Contains(msg, "1 个全部采样 IP 不可达") {
		t.Fatalf("FormatPreflightLog 未区分失败类型: %q", msg)
	}
}

func TestDirectProxyResolverLiteralsAndDoHFallback(t *testing.T) {
	origDNS, origLookup, origDoH := queryDNSFn, lookupIPFn, queryDoHFn
	t.Cleanup(func() {
		queryDNSFn = origDNS
		lookupIPFn = origLookup
		queryDoHFn = origDoH
		ResetHosts()
	})

	if resolver.ProxyServerHostResolver == nil || !resolver.ProxyServerHostResolver.Invalid() {
		t.Fatal("ProxyServerHostResolver 应在 init 中注册且 Invalid() 返回 true")
	}

	r := newDirectProxyResolver()
	// 1. 字面量 IP 直接短路返回，且协议族不匹配返回 ErrIPVersion
	if ips, err := r.LookupIPv4(context.Background(), "127.0.0.1"); err != nil || len(ips) != 1 || ips[0] != netip.MustParseAddr("127.0.0.1") {
		t.Fatalf("LookupIPv4 literal = %v, err=%v", ips, err)
	}
	if _, err := r.LookupIPv6(context.Background(), "127.0.0.1"); !errors.Is(err, resolver.ErrIPVersion) {
		t.Fatalf("LookupIPv6(v4 literal) err = %v, want ErrIPVersion", err)
	}
	if ips, err := r.LookupIP(context.Background(), "::1"); err != nil || len(ips) != 1 || ips[0] != netip.MustParseAddr("::1") {
		t.Fatalf("LookupIP(v6 literal) = %v, err=%v", ips, err)
	}

	// 2. 域名走 DoH 兜底且命中 30s 缓存
	var dohHits atomic.Int32
	wantIP := netip.MustParseAddr("203.0.113.77")
	queryDNSFn = func(context.Context, string, string, uint16) []netip.Addr { return nil }
	lookupIPFn = func(context.Context, string, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("198.18.0.7")}, nil
	}
	queryDoHFn = func(_ context.Context, ep, _ string, qtype uint16) []netip.Addr {
		if qtype == dns.TypeA && ep == preflightDoHEndpoints[0] {
			dohHits.Add(1)
			return []netip.Addr{wantIP}
		}
		return nil
	}

	for i := 0; i < 2; i++ {
		ips, err := r.LookupIP(context.Background(), "proxy.example.com")
		if err != nil || len(ips) != 1 || ips[0] != wantIP {
			t.Fatalf("LookupIP #%d = %v, err=%v", i+1, ips, err)
		}
	}
	if dohHits.Load() != 1 {
		t.Fatalf("同域名第二次解析应命中缓存，实际 DoH 调用 %d 次", dohHits.Load())
	}
	r.ClearCache()
	if _, err := r.LookupIP(context.Background(), "proxy.example.com"); err != nil {
		t.Fatalf("ClearCache 后重新解析失败: %v", err)
	}
	if dohHits.Load() != 2 {
		t.Fatalf("ClearCache 后应触发第二次 DoH 解析，实际 %d 次", dohHits.Load())
	}
}
