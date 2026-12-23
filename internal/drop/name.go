package drop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const maxNameBytes = 4 * 255

var errName = errors.New("文件名不可用，请去掉路径、隐藏前缀、特殊字符或缩短文件名")

func units(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// Apply a common subset of APFS and NTFS names on either end. In particular
// never allow alternate data streams, device names, or directional overrides.
func validate(name string, size int64) error {
	if size < 0 || size > MaxSize {
		return errors.New("单个文件大小须在 0 到 100 GiB 之间")
	}
	if name == "" || len(name) > maxNameBytes || !utf8.ValidString(name) || units(name) > 255 ||
		!filepath.IsLocal(name) || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") ||
		strings.TrimSpace(name) != name || strings.ContainsAny(name, "<>:\"/\\|?*") {
		return errName
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) && r != 0x200D && r != 0x200C {
			return errName
		}
	}
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	stem = strings.TrimRight(stem, " ")
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return errName
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		tail := stem[3:]
		if utf8.RuneCountInString(tail) == 1 && strings.Contains("0123456789¹²³", tail) {
			return errName
		}
	}
	return nil
}

// Hard-link the verified file under a fresh name. Link refuses to replace any
// existing entry, including a symlink or a file created by another transfer.
// The staging name is always removed separately; no check-then-rename race.
func publish(root *os.Root, tmp, name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 0; i < 128; i++ {
		target := name
		if i != 0 {
			suffix := fmt.Sprintf(" (%d)", i)
			for units(stem)+len(suffix)+units(ext) > 255 && stem != "" {
				_, n := utf8.DecodeLastRuneInString(stem)
				stem = stem[:len(stem)-n]
			}
			if stem == "" {
				return "", errName
			}
			target = stem + suffix + ext
		}
		if err := root.Link(tmp, target); err == nil {
			return target, nil
		} else if !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("无法保存文件（接收目录需支持硬链接）%w", err)
		}
	}
	return "", errors.New("同名文件过多，请先清理接收目录")
}
