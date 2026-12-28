package nodepool

import (
	"reflect"
	"strings"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/quic-go"
)

// DefaultQUICInitialPacketSize 采用 RFC 9000 最小 QUIC Initial 包长（1200 字节）。
// mihomo 的 TUIC / Hysteria2 / Hysteria / ShadowQUIC 出站未显式设置 InitialPacketSize，
// quic-go 会回落到 1280 字节并叠加 Windows IP_DONTFRAGMENT=1，在路径 MTU 为 1280、PPPoE
// 或校园网/运营商丢弃 1280+ 字节 Initial 包的链路中会导致握手静默超时；握手成功后 PMTU 探测仍会自动上探。
const DefaultQUICInitialPacketSize uint16 = 1200

var quicConfigPtrType = reflect.TypeOf((*quic.Config)(nil))

// patchQUICInitialPacketSize 在代理拨号器首次使用前，为出站适配器中未指定 InitialPacketSize（== 0）的
// *quic.Config 写入保守初值，返回成功修补的配置数量。
func patchQUICInitialPacketSize(proxy C.Proxy, size uint16) int {
	if proxy == nil || size == 0 {
		return 0
	}
	visited := make(map[uintptr]struct{}, 8)
	if adapter := proxy.Adapter(); adapter != nil {
		return patchQUICValue(reflect.ValueOf(adapter), size, 0, visited)
	}
	return patchQUICValue(reflect.ValueOf(proxy), size, 0, visited)
}

func patchQUICValue(v reflect.Value, size uint16, depth int, visited map[uintptr]struct{}) int {
	if !v.IsValid() || depth > 3 {
		return 0
	}
	if v.Kind() == reflect.Interface {
		if v.IsNil() {
			return 0
		}
		return patchQUICValue(v.Elem(), size, depth, visited)
	}
	if v.Type() == quicConfigPtrType {
		if v.IsNil() {
			return 0
		}
		var cfg *quic.Config
		if v.CanInterface() {
			cfg, _ = v.Interface().(*quic.Config)
		} else if v.CanAddr() {
			cfg = *(**quic.Config)(v.Addr().UnsafePointer())
		}
		if cfg != nil && cfg.InitialPacketSize == 0 {
			cfg.InitialPacketSize = size
			return 1
		}
		return 0
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return 0
		}
		ptr := v.Pointer()
		if _, seen := visited[ptr]; seen {
			return 0
		}
		visited[ptr] = struct{}{}
		elem := v.Elem()
		if elem.Kind() != reflect.Struct {
			return 0
		}
		if !isMihomoPackage(elem.Type().PkgPath()) {
			return 0
		}
		return patchQUICStruct(elem, size, depth+1, visited)
	}
	if v.Kind() == reflect.Struct {
		if !isMihomoPackage(v.Type().PkgPath()) {
			return 0
		}
		return patchQUICStruct(v, size, depth+1, visited)
	}
	return 0
}

func patchQUICStruct(s reflect.Value, size uint16, depth int, visited map[uintptr]struct{}) int {
	patched := 0
	n := s.NumField()
	for i := 0; i < n; i++ {
		f := s.Field(i)
		switch f.Kind() {
		case reflect.Pointer, reflect.Struct, reflect.Interface:
			patched += patchQUICValue(f, size, depth, visited)
		}
	}
	return patched
}

func isMihomoPackage(pkgPath string) bool {
	return strings.HasPrefix(pkgPath, "github.com/metacubex/")
}
