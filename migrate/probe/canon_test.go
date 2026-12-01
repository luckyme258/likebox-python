package main

import "testing"

// 期望值由 Python 生成：
//
//	hashlib.sha256(json.dumps({"v": s}, ensure_ascii=False,
//	                          sort_keys=True, separators=(",", ":")).encode()).hexdigest()
//
// 这组用例盯住同步哈希最容易和 Python 分叉的地方：& < > 的 HTML 转义、引号与
// 反斜杠、控制字符、非 ASCII、U+2028 行分隔符、DEL 与垂直制表符。
func TestCanonicalMatchesPython(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"amp", "a&b", "39bb133455dd872d9a4390868b85ebb8a47de9f7fa6e2404f4d3789de3b76ad6"},
		{"angle", "<x>", "32a62d70e64e7f7fa3405bc4d00aad37ce2022241f62dfc992fdafa9f74a2b3d"},
		{"quote", `quote"inside`, "d3200a35a30c388fe86c29132fbc4c6e4da2035b5db4cf6d0df4dc7ea3f4f5ce"},
		{"backslash", `back\slash`, "76671336553551a232e28160e41f90ddb78c7779849d0966c268c0c6e608c609"},
		{"ctrl", "ctrl\x01char", "8eaa986b940d81bc8af77b8d57a8efcaa2a802bdc352af3b5cc9e868733aa6a8"},
		{"emoji", "\U0001F600 emoji", "e55bc198002a307f9d4f1d1d923fe1626a05a65760d902f9ba917ecac2ef598a"},
		{"u2028", "line\u2028sep", "934f4ac5082913043ce1659f3b31bd3a7c6aca8c5b386e4ea1d33f25f4549837"},
		{"cjk", "中文&<标签>", "7f4bdfa90cc4bab24750148e28fcaafad4a751d17f5bab7ed6f45c4956bab9e0"},
		{"spaces", "  spaced  ", "b75adb88f754f283eb0a40269ced9e75bddd541a17140fe619813508aea648e3"},
		{"url", "https://e.com/p?a=1&b=2", "f672410e3fcd4c0abfb146bc7d7761d65105699addac64db4ca742b47594c878"},
		{"del", "\x7f", "92ea033d59ffd80063dc8bffb27f540f53bc8c8a33c3a5ad67651727b50bc47c"},
		{"vtab", "\x0b", "cba4d3681a09b1be933a71b1bdea68c02863c7cdcd43387d25923292e7c81d3c"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := jsonHash(map[string]any{"v": tc.value})
			if err != nil {
				t.Fatalf("哈希失败: %v", err)
			}
			if got != tc.want {
				t.Fatalf("与 Python 不一致\n got  %s\n want %s", got, tc.want)
			}
		})
	}
}
