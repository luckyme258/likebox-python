package store

import (
	"net/url"
	"strings"
)

// HostOf 复刻 app.py 的 host_of：
//
//	return (urlsplit(url).hostname or "").lower()
//
// 已知差异：Python 的 urlsplit 对含有换行/制表符或空格的主机会「先清理再解析」，
// 而 Go 的 url.Parse 直接报错。这种 URL 本来就是脏数据，两边都回落成空串之外
// 的情况只影响 host 列（该列由 upgrade_schema 回填，不参与用户可见排序），
// 因此选择保持「解析失败即空串」，与 Python 抛出 ValueError 时一致。
func HostOf(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	// url.Hostname 会剥掉 userinfo 与端口，但不会小写；Python 的 hostname 会小写。
	return strings.ToLower(parsed.Hostname())
}
