package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// canonical 必须与 Python 完全等价：
//
//	json.dumps(v, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
//
// 不能用 encoding/json：即使关掉 SetEscapeHTML，它仍然会把 U+2028 / U+2029
// 转义成 \u2028，而 Python 在 ensure_ascii=False 时是原样输出的。实测差异会
// 直接让同步哈希分叉。所以这里手写一个受控编码器，只支持迁移实际用到的类型：
// map[string]any / []any / []string / string / int64 / int / bool / nil。
func canonical(v any) (string, error) {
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

func jsonHash(v any) (string, error) {
	text, err := canonical(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:]), nil
}
