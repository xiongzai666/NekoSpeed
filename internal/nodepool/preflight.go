// Package nodepool 的 preflight：测试前探测节点服务器域名解析出的全部 IP，
// 并发 TCP 连接节点端口，挑出当前可达的 IP 注入 mihomo DefaultHosts，
// 避免 DDNS 轮换 IP 池中被封锁的 IP 被随机选中导致整节点测试失败。
//
// 针对"权威 DNS 每次应答只给池中一个 IP、TTL 极短"的轮换型域名，
// 单一系统解析只能看到池的一个样本；这里并行直查多个公共 DNS，
// 利用各递归缓存互相独立，一次收割池中多个 IP 再逐一探测。
package nodepool

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/mihomo/component/resolver"
	"github.com/metacubex/mihomo/component/trie"
	"github.com/miekg/dns"

	"nekospeed/internal/model"
)

// ResetHosts 清空 mihomo 全局 DefaultHosts 与代理域名直连解析缓存，避免 Web UI 多次测速间残留旧映射。
func ResetHosts() {
	resolver.DefaultHosts = resolver.NewHosts(trie.New[resolver.HostValue]())
	if resolver.ProxyServerHostResolver != nil {
		resolver.ProxyServerHostResolver.ClearCache()
	}
}

// PreflightTimeout 单个 IP:port 的 TCP 探测超时。
// 需短于 GFW 封 IP 的典型黑洞表现（SYN 无回应），2s 足够区分。
const PreflightTimeout = 2 * time.Second

// preflightDNServers 用于采集轮换 IP 池样本的公共递归 DNS。
// 各递归缓存独立，同一时刻可能持有池中不同 IP。
var preflightDNServers = []string{
	"223.5.5.5:53",    // 阿里
	"119.29.29.29:53", // 腾讯
	"114.114.114.114:53",
	"1.12.12.12:53", // 腾讯 DNSPod 新地址
}

// PreflightResult 汇总预检结果。
type PreflightResult struct {
	PinnedHosts    int      // 成功钉住 IP 的域名数
	DNSFailedHosts []string // DNS 未采到任何有效非 Fake-IP 的域名
	FailedHosts    []string // 已采到公网 IP 但 TCP 探活全部不可达的域名
	SkippedHosts   int      // 服务器本身为 IP 字面量而跳过的数量
}

// PreflightServers 对 nodes 中出现的服务器域名做可达性预检。
// 命中的域名写入 resolver.DefaultHosts（mihomo 解析时优先于 DNS）。
// 服务器为 IP 字面量的节点不参与；检测到本地 TUN 开启时，对纯 UDP 节点（如 Hysteria2 / TUIC）
// 跳过 TCP 探活，但仍通过直连 DNS 解析真实 IP 并钉入 DefaultHosts，防止拨号误连 Fake-IP。
// 上下文取消时提前返回。
func PreflightServers(ctx context.Context, nodes []model.Node) PreflightResult {
	type hostInfo struct {
		ports map[uint16]struct{}
	}
	hosts := map[string]*hostInfo{}
	var order []string
	udpHosts := map[string]struct{}{}
	var udpOrder []string
	res := PreflightResult{}

	for _, n := range nodes {
		server := n.Server
		if server == "" {
			continue
		}
		if _, err := netip.ParseAddr(server); err == nil {
			res.SkippedHosts++
			continue // 已是 IP，无需预检
		}
		if isUDPOnlyNode(n) {
			if _, ok := udpHosts[server]; !ok {
				udpHosts[server] = struct{}{}
				udpOrder = append(udpOrder, server)
			}
			res.SkippedHosts++
			continue // 纯 UDP 协议（如 Hysteria2 / TUIC），不适用 TCP 端口预检
		}
		p := rawPort(n.Raw)
		if p == 0 {
			res.SkippedHosts++
			continue
		}
		h, ok := hosts[server]
		if !ok {
			h = &hostInfo{ports: map[uint16]struct{}{}}
			hosts[server] = h
			order = append(order, server)
		}
		h.ports[p] = struct{}{}
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, host := range order {
		info := hosts[host]
		wg.Add(1)
		go func(host string, ports map[uint16]struct{}) {
			defer wg.Done()
			good, dnsOK := probeHost(ctx, host, ports)
			mu.Lock()
			defer mu.Unlock()
			if !dnsOK {
				res.DNSFailedHosts = append(res.DNSFailedHosts, host)
				return
			}
			if len(good) == 0 {
				res.FailedHosts = append(res.FailedHosts, host)
				return
			}
			hv, err := resolver.NewHostValueByIPs(good)
			if err != nil {
				res.FailedHosts = append(res.FailedHosts, host)
				return
			}
			if err := resolver.DefaultHosts.Insert(host, hv); err != nil {
				res.FailedHosts = append(res.FailedHosts, host)
				return
			}
			res.PinnedHosts++
		}(host, info.ports)
	}

	if GetNetworkEnv().TUNDetected {
		for _, host := range udpOrder {
			if _, hasTCP := hosts[host]; hasTCP {
				continue
			}
			wg.Add(1)
			go func(host string) {
				defer wg.Done()
				ips := sampleIPs(ctx, host)
				if len(ips) == 0 {
					if s := ResolveHostDirect(ctx, host); s != "" {
						if addr, err := netip.ParseAddr(s); err == nil {
							ips = []netip.Addr{addr.Unmap()}
						}
					}
				}
				if len(ips) == 0 {
					mu.Lock()
					res.DNSFailedHosts = append(res.DNSFailedHosts, host)
					mu.Unlock()
					return
				}
				hv, err := resolver.NewHostValueByIPs(ips)
				if err != nil {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				if err := resolver.DefaultHosts.Insert(host, hv); err == nil {
					res.PinnedHosts++
				}
			}(host)
		}
	}

	wg.Wait()
	sort.Strings(res.DNSFailedHosts)
	sort.Strings(res.FailedHosts)
	return res
}

// probeHost 采集 host 的多个 IP 池样本并探测可达性，返回活 IP 列表与是否至少采到过有效公网 IP。
// 第一轮：多公共 DNS 并行采样 + 系统解析（全空时自动回退 DoH）；全部探测失败时等待缓存过期后第二轮。
func probeHost(ctx context.Context, host string, ports map[uint16]struct{}) ([]netip.Addr, bool) {
	portList := make([]uint16, 0, len(ports))
	for p := range ports {
		portList = append(portList, p)
	}
	if len(portList) == 0 {
		return nil, false
	}

	anyDNS := false
	for round := 0; round < 2; round++ {
		if round > 0 {
			// 等递归缓存（TTL 通常 5s）过期后再采样一轮
			timer := time.NewTimer(6 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, anyDNS
			case <-timer.C:
			}
		}
		ips := sampleIPs(ctx, host)
		if len(ips) == 0 {
			return nil, anyDNS
		}
		anyDNS = true
		if good := probeIPs(ctx, ips, portList); len(good) > 0 {
			return good, true
		}
	}
	return nil, anyDNS
}

var (
	queryDNSFn = queryDNSDirect
	lookupIPFn = func(ctx context.Context, network, host string) ([]net.IP, error) {
		return net.DefaultResolver.LookupIP(ctx, network, host)
	}
)

// sampleIPs 通过多个公共 DNS 与系统解析并行采集 host 的 IP（优先 A 记录；A 为空时补充 AAAA 记录，自动过滤 Fake-IP 并去重）。
func sampleIPs(ctx context.Context, host string) []netip.Addr {
	if ips := sampleRecordSet(ctx, host, "ip4", dns.TypeA, func(a netip.Addr) bool {
		return a.Is4() && !IsFakeIPAddr(a)
	}); len(ips) > 0 {
		return ips
	}
	if ctx.Err() != nil {
		return nil
	}
	return sampleRecordSet(ctx, host, "ip6", dns.TypeAAAA, func(a netip.Addr) bool {
		return a.Is6() && !IsFakeIPAddr(a)
	})
}

func sampleRecordSet(ctx context.Context, host, network string, qtype uint16, accept func(netip.Addr) bool) []netip.Addr {
	var mu sync.Mutex
	seen := map[netip.Addr]struct{}{}
	var wg sync.WaitGroup

	add := func(a netip.Addr) {
		a = a.Unmap()
		if !accept(a) {
			return
		}
		mu.Lock()
		seen[a] = struct{}{}
		mu.Unlock()
	}

	for _, srv := range preflightDNServers {
		wg.Add(1)
		go func(server string) {
			defer wg.Done()
			for _, ip := range queryDNSFn(ctx, server, host, qtype) {
				add(ip)
			}
		}(srv)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		lctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if ips, err := lookupIPFn(lctx, network, host); err == nil {
			for _, ip := range ips {
				if a, ok := netip.AddrFromSlice(ip); ok {
					add(a)
				}
			}
		}
	}()
	wg.Wait()

	// 当 53 端口被封禁且系统 DNS 均被 TUN 劫持为 Fake-IP 时，回退经物理网卡 TCP 443 直查 IP 字面量 DoH。
	if len(seen) == 0 && ctx.Err() == nil {
		var dwg sync.WaitGroup
		for _, ep := range preflightDoHEndpoints {
			dwg.Add(1)
			go func(endpoint string) {
				defer dwg.Done()
				for _, ip := range queryDoHFn(ctx, endpoint, host, qtype) {
					add(ip)
				}
			}(ep)
		}
		dwg.Wait()
	}

	out := make([]netip.Addr, 0, len(seen))
	for a := range seen {
		out = append(out, a)
	}
	return out
}

// probeIPs 并发 TCP 探测 ips；只要任一节点端口连通即视为该 IP 存活，按通过端口数从高到低排序（同分保持输入顺序）。
var tcpProbeFn = tcpProbe

func probeIPs(ctx context.Context, ips []netip.Addr, portList []uint16) []netip.Addr {
	type result struct {
		ip    netip.Addr
		score int
	}
	results := make([]result, len(ips))
	var wg sync.WaitGroup
	for i, ip := range ips {
		wg.Add(1)
		go func(i int, ip netip.Addr) {
			defer wg.Done()
			var okCount atomic.Int32
			var pwg sync.WaitGroup
			for _, p := range portList {
				pwg.Add(1)
				go func(port uint16) {
					defer pwg.Done()
					if tcpProbeFn(ctx, ip, port) {
						okCount.Add(1)
					}
				}(p)
			}
			pwg.Wait()
			results[i] = result{ip: ip, score: int(okCount.Load())}
		}(i, ip)
	}
	wg.Wait()

	var passed []result
	for _, r := range results {
		if r.score > 0 {
			passed = append(passed, r)
		}
	}
	sort.SliceStable(passed, func(i, j int) bool {
		return passed[i].score > passed[j].score
	})
	good := make([]netip.Addr, len(passed))
	for i, r := range passed {
		good[i] = r.ip
	}
	return good
}

// tcpProbe 以 PreflightTimeout 尝试经物理网卡 TCP 连接 ip:port，成功即视为该 IP 存活。
func tcpProbe(ctx context.Context, ip netip.Addr, port uint16) bool {
	pctx, cancel := context.WithTimeout(ctx, PreflightTimeout)
	defer cancel()
	conn, err := DialDirectContext(pctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(int(port))))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// isUDPOnlyNode 判断节点是否为纯 UDP 协议（如 Hysteria2 / Hysteria / TUIC / WireGuard）。
// 这类节点服务端往往不监听 TCP 端口，对其执行 TCP SYN 探测会误判为不可达并白白等待 6 秒。
func isUDPOnlyNode(n model.Node) bool {
	t := strings.ToLower(strings.TrimSpace(n.Type))
	if n.Raw != nil {
		if rt, ok := n.Raw["type"].(string); ok && rt != "" {
			t = strings.ToLower(strings.TrimSpace(rt))
		}
	}
	switch t {
	case "hysteria2", "hy2", "hysteria", "hy", "tuic", "wireguard", "wg":
		return true
	}
	return false
}

// rawPort 从 clash 节点配置中提取端口（int / float64 / string 均可）。
func rawPort(raw map[string]any) uint16 {
	if raw == nil {
		return 0
	}
	switch v := raw["port"].(type) {
	case int:
		return uint16(v)
	case int64:
		return uint16(v)
	case float64:
		return uint16(v)
	case string:
		if p, err := strconv.Atoi(v); err == nil {
			return uint16(p)
		}
	}
	return 0
}

// FormatPreflightLog 输出一行预检摘要日志，区分 DNS 解析失败与采样 IP 不可达。
func FormatPreflightLog(r PreflightResult) string {
	if r.PinnedHosts == 0 && len(r.DNSFailedHosts) == 0 && len(r.FailedHosts) == 0 {
		return ""
	}
	s := fmt.Sprintf("预检：%d 个服务器域名已锁定可达 IP", r.PinnedHosts)
	if len(r.DNSFailedHosts) > 0 {
		s += fmt.Sprintf("，%d 个域名 DNS 解析失败/均为 Fake-IP（%v）", len(r.DNSFailedHosts), r.DNSFailedHosts)
	}
	if len(r.FailedHosts) > 0 {
		s += fmt.Sprintf("，%d 个全部采样 IP 不可达（%v）", len(r.FailedHosts), r.FailedHosts)
	}
	return s
}
