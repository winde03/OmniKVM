// Package feed defines the signed contract shared by release tooling and the
// online updater. Both downloads are bound to one version and one repository.
package feed

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
)

const (
	Repository = "winde03/OmniKVM"
	Metadata   = "OmniKVM-update.json"
	Mac        = "OmniKVM.pkg"
	Windows    = "OmniKVM.exe"
	MaxBytes   = 256 << 20
	// A base64 encoded Ed25519 public key. The corresponding private key
	// belongs only on the release machine, never in a build or repository.
	PublicKey = "01FMhgHMGTVjUtF7IXTih0YyL7X9XfgNAcq+z4szLpo="
)

type Asset struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Release struct {
	Version string `json:"version"`
	Mac     Asset  `json:"mac"`
	Windows Asset  `json:"windows"`
}

type signed struct {
	Release   Release `json:"release"`
	Signature string  `json:"signature"`
}

var ErrInvalid = errors.New("更新签名、版本或文件校验失败，已取消安装")

// GitHub prereleases are indicated by the release flag. Only canonical
// vMAJOR.MINOR.PATCH tags are eligible, independent of publishing order.
func Parse(version string) ([3]int, bool) {
	var n [3]int
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return n, false
	}
	for i, part := range parts {
		v, err := strconv.ParseUint(part, 10, 31)
		if err != nil || strconv.FormatUint(v, 10) != part {
			return n, false
		}
		n[i] = int(v)
	}
	return n, true
}

func Inspect(r io.Reader) (Asset, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return Asset{}, err
	}
	if n <= 0 || n > MaxBytes {
		return Asset{}, ErrInvalid
	}
	return Asset{Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

func (a Asset) valid() bool {
	b, err := hex.DecodeString(a.SHA256)
	return a.Size > 0 && a.Size <= MaxBytes && err == nil && len(b) == sha256.Size && hex.EncodeToString(b) == a.SHA256
}

func (r Release) payload() ([]byte, error) {
	if _, ok := Parse(r.Version); !ok || !r.Mac.valid() || !r.Windows.valid() {
		return nil, ErrInvalid
	}
	b, err := json.Marshal(r)
	return append([]byte("OmniKVM update v1\n"+Repository+"\n"), b...), err
}

func Sign(r Release, key ed25519.PrivateKey) ([]byte, error) {
	b, err := r.payload()
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return nil, ErrInvalid
	}
	return json.MarshalIndent(signed{r, base64.StdEncoding.EncodeToString(ed25519.Sign(key, b))}, "", "  ")
}

func Verify(data []byte, version, public string) (Release, error) {
	var s signed
	if json.Unmarshal(data, &s) != nil || s.Release.Version != version {
		return Release{}, ErrInvalid
	}
	key, err := base64.StdEncoding.DecodeString(public)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return Release{}, ErrInvalid
	}
	sig, err := base64.StdEncoding.DecodeString(s.Signature)
	if err != nil {
		return Release{}, ErrInvalid
	}
	b, err := s.Release.payload()
	if err != nil || !ed25519.Verify(key, b, sig) {
		return Release{}, ErrInvalid
	}
	return s.Release, nil
}
