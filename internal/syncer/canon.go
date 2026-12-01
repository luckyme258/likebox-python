// Package syncer 收纳「同步指纹」所需的编码与行采集逻辑。
//
// 这一层存在的唯一理由：Python 与 Go 必须对同一份数据算出同一个哈希。任何一处
// 编码差异都会让同步永远收敛不了，且症状是「某几条数据反复来回传」而不是报错，
// 极难定位。所以这里刻意不用 encoding/json。
package syncer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Canonical 复刻 Python 的
//
//	json.dumps(v, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
//
// 不能用 encoding/json：即使关掉 SetEscapeHTML，它仍然会把 U+2028 / U+2029
// 转义成 \u2028，而 Python 在 ensure_ascii=False 时是原样输出的。实测这一条
// 就会让指纹分叉。
//
// 只支持迁移实际用到的类型：map[string]any / []any / []string / string /
// int64 / int / bool / nil。遇到别的类型直接报错，不要静默降级。
func Canonical(v any) (string, error) {
	var builder strings.Builder
	if err := writeValue(&builder, v); err != nil {
		return "", err
	}
	return builder.String(), nil
}

func writeValue(builder *strings.Builder, v any) error {
	switch value := v.(type) {
	case nil:
		builder.WriteString("null")
	case string:
		writeString(builder, value)
	case bool:
		if value {
			builder.WriteString("true")
		} else {
			builder.WriteString("false")
		}
	case int:
		builder.WriteString(strconv.Itoa(value))
	case int64:
		builder.WriteString(strconv.FormatInt(value, 10))
	case []string:
		builder.WriteByte('[')
		for index, item := range value {
			if index > 0 {
				builder.WriteByte(',')
			}
			writeString(builder, item)
		}
		builder.WriteByte(']')
	case []any:
		builder.WriteByte('[')
		for index, item := range value {
			if index > 0 {
				builder.WriteByte(',')
			}
			if err := writeValue(builder, item); err != nil {
				return err
			}
		}
		builder.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		builder.WriteByte('{')
		for index, key := range keys {
			if index > 0 {
				builder.WriteByte(',')
			}
			writeString(builder, key)
			builder.WriteByte(':')
			if err := writeValue(builder, value[key]); err != nil {
				return err
			}
		}
		builder.WriteByte('}')
	default:
		return fmt.Errorf("canonical: 不支持的类型 %T", v)
	}
	return nil
}

// writeString 复刻 Python 的 JSON 字符串转义规则：
//   - 只转义 " 与 \
//   - 控制字符用 \b \f \n \r \t 或 \u00xx（小写十六进制）
//   - 0x7f 与所有非 ASCII 字符原样输出（含 U+2028 / U+2029）
func writeString(builder *strings.Builder, value string) {
	builder.WriteByte('"')
	for _, char := range value {
		switch char {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			if char < 0x20 {
				builder.WriteString(`\u00`)
				builder.WriteString(hexPair(char))
			} else {
				builder.WriteRune(char)
			}
		}
	}
	builder.WriteByte('"')
}

func hexPair(char rune) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[(char>>4)&0xf], digits[char&0xf]})
}

// Hash 是对 Canonical 结果取 SHA-256（十六进制，全小写）。Python 侧是
// hashlib.sha256(...).hexdigest()，两边必须给同样的输入。
func Hash(v any) (string, error) {
	text, err := Canonical(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:]), nil
}
