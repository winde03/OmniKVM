package update

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"omnikvm/internal/update/feed"
)

type mockGitHub func(*http.Request) (*http.Response, error)

func (f mockGitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func mockResponse(code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code, Header: http.Header{}, ContentLength: int64(len(body)),
		Body: io.NopCloser(strings.NewReader(body)),
	}
}

func TestGitHubLatest(t *testing.T) {
	const list = `[
		{"tag_name":"v0.4.1","draft":true},
		{"tag_name":"v0.3.10","prerelease":true},
		{"tag_name":"v0.3.9"},
		{"tag_name":"v1.0.0-rc1"},
		{"tag_name":"v00.5.1"},
		{"tag_name":"v9.1.0/invalid"},
		{"tag_name":"9.0.0"},
		{"tag_name":"v0.2.40"}
	]`
	for _, tc := range []struct {
		name, current string
		status        int
		body, want    string
		err           error
	}{
		{"preview", "0.3.3", 200, list, "0.3.10", nil},
		{"no downgrade", "0.4.0", 200, list, "0.4.0", nil},
		{"same version", "0.3.10", 200, list, "0.3.10", nil},
		{"no valid tags", "0.3.3", 200, `[{"tag_name":"v0.4.0","draft":true}]`, "", errMissing},
		{"invalid current", "v0.3.3", 0, "", "", feed.ErrInvalid},
		{"missing", "0.3.3", 404, "", "", errMissing},
		{"outage", "0.3.3", 502, "", "", errNetwork},
		{"unreadable", "0.3.3", 200, "[", "", errNetwork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient()
			c.client.Transport = mockGitHub(func(req *http.Request) (*http.Response, error) {
				if tc.status == 0 || req.URL.String() != releasesURL || req.Method != "GET" || req.Header.Get("Accept") != "application/vnd.github+json" {
					t.Fatalf("unexpected API request %s", req.URL)
				}
				return mockResponse(tc.status, tc.body), nil
			})
			got, err := c.Latest(t.Context(), tc.current)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestGitHubRedirects(t *testing.T) {
	const asset = "https://release-assets.githubusercontent.com/download"
	for _, target := range []string{
		asset, "https://objects.githubusercontent.com/asset",
		"http://github.com/file", "https://github.com.other.invalid/asset",
		"https://github.com:444/file", "https://name@github.com/file", "https://other.invalid/file",
	} {
		t.Run(target, func(t *testing.T) {
			allow := target == asset || target == "https://objects.githubusercontent.com/asset"
			c := NewClient()
			n := 0
			c.client.Transport = mockGitHub(func(req *http.Request) (*http.Response, error) {
				n++
				if n == 1 {
					r := mockResponse(302, "")
					r.Header.Set("Location", target)
					return r, nil
				}
				if !allow || n != 2 || req.URL.String() != target {
					t.Fatalf("unexpected follow to %s", req.URL)
				}
				return mockResponse(200, "asset"), nil
			})
			got, err := c.read(t.Context(), "https://github.com/first", 32)
			if allow {
				if err != nil || string(got) != "asset" || n != 2 {
					t.Fatalf("got %q %v after %d requests", got, err, n)
				}
			} else if !errors.Is(err, errNetwork) || n != 1 {
				t.Fatalf("got %v after %d requests", err, n)
			}
		})
	}
}

const fixtureVersion = "0.3.4"

func TestGitHubDownload(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(pub)
	mac, pc := strings.Repeat("mac", 40000), strings.Repeat("windows", 20000)
	inspect := func(s string) feed.Asset {
		a, e := feed.Inspect(strings.NewReader(s))
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	release := feed.Release{Version: fixtureVersion, Mac: inspect(mac), Windows: inspect(pc)}
	sign := func(r feed.Release) string {
		b, e := feed.Sign(r, priv)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	valid := sign(release)
	old := release
	old.Version = "0.3.3"
	altered := strings.Replace(valid, release.Mac.SHA256, release.Windows.SHA256, 1)
	malformed := strings.Replace(valid, `"signature": "`, `"signature": "!`, 1)
	for _, tc := range []struct {
		name, system, manifest, body string
		chunked, exists              bool
		err                          error
	}{
		{"Mac", "darwin", valid, mac, false, false, nil},
		{"Windows chunked", "windows", valid, pc, true, false, nil},
		{"invalid signature", "darwin", malformed, "", false, false, feed.ErrInvalid},
		{"altered other platform metadata", "windows", altered, "", false, false, feed.ErrInvalid},
		{"wrong version", "darwin", sign(old), "", false, false, feed.ErrInvalid},
		{"oversize metadata", "windows", strings.Repeat(" ", 8193), "", false, false, feed.ErrInvalid},
		{"truncated asset", "darwin", valid, mac[1:], false, false, feed.ErrInvalid},
		{"too large", "windows", valid, pc + "x", false, false, feed.ErrInvalid},
		{"chunked overflow", "darwin", valid, mac + "x", true, false, feed.ErrInvalid},
		{"chunked short", "windows", valid, pc[:10], true, false, feed.ErrInvalid},
		{"incorrect digest", "darwin", valid, "X" + mac[1:], false, false, feed.ErrInvalid},
		{"never overwrite", "windows", valid, pc, false, true, errStorage},
		{"unavailable OS", "linux", valid, "", false, false, errMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := feed.Mac
			if tc.system == "windows" {
				name = feed.Windows
			}
			c := NewClient()
			c.public, c.system = key, tc.system
			base := "https://github.com/" + feed.Repository + "/releases/download/v" + fixtureVersion + "/"
			requests := 0
			c.client.Transport = mockGitHub(func(req *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 && req.URL.String() == base+feed.Metadata {
					return mockResponse(200, tc.manifest), nil
				}
				if requests != 2 || tc.body == "" || req.URL.String() != base+name {
					t.Fatalf("unexpected request %s", req.URL)
				}
				r := mockResponse(200, tc.body)
				if tc.chunked {
					r.ContentLength = -1
				}
				return r, nil
			})
			dir := t.TempDir()
			target := filepath.Join(dir, name)
			if tc.exists {
				if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var progress []int
			file, digest, err := c.Download(t.Context(), fixtureVersion, dir, func(p int) { progress = append(progress, p) })
			if !errors.Is(err, tc.err) {
				t.Fatalf("got %v, want %v", err, tc.err)
			}
			data, readErr := os.ReadFile(target)
			if tc.err != nil {
				if file != "" || digest != "" || slices.Contains(progress, 100) {
					t.Fatalf("invalid download accepted %q %q %v", file, digest, progress)
				}
				if tc.exists {
					if readErr != nil || string(data) != "original" {
						t.Fatal("existing file changed")
					}
				} else if !errors.Is(readErr, os.ErrNotExist) {
					t.Fatal("partial download left on disk")
				}
				return
			}
			if file != target || readErr != nil || !bytes.Equal(data, []byte(tc.body)) || digest != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Fatal("incorrect verified download")
			}
			if len(progress) < 2 || progress[0] <= 0 || progress[len(progress)-1] != 100 {
				t.Fatalf("missing progress %v", progress)
			}
			for i := 1; i < len(progress); i++ {
				if progress[i] <= progress[i-1] {
					t.Fatalf("progress not increasing %v", progress)
				}
			}
		})
	}
}

func TestUpdateManifestValidation(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a, err := feed.Inspect(strings.NewReader("asset"))
	if err != nil {
		t.Fatal(err)
	}
	rel := feed.Release{Version: fixtureVersion, Mac: a, Windows: a}
	b, err := feed.Sign(rel, priv)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"bad", base64.StdEncoding.EncodeToString(make([]byte, len(pub)))} {
		if _, err := feed.Verify(b, fixtureVersion, key); !errors.Is(err, feed.ErrInvalid) {
			t.Fatalf("invalid public key accepted: %v", err)
		}
	}
	for _, bad := range []feed.Asset{
		{Size: 0, SHA256: a.SHA256},
		{Size: feed.MaxBytes + 1, SHA256: a.SHA256},
		{Size: 1, SHA256: "invalid"},
		{Size: 1, SHA256: strings.ToUpper(a.SHA256)},
	} {
		rel.Windows = bad
		if _, err := feed.Sign(rel, priv); !errors.Is(err, feed.ErrInvalid) {
			t.Fatal("signed invalid metadata")
		}
	}
	for _, bad := range []string{"", "1.2", "1.02.3", "0.3.-4", "1.2.3.4", "1.2.3-beta", "1.2.9999999999"} {
		if _, ok := feed.Parse(bad); ok {
			t.Fatalf("version %q accepted", bad)
		}
	}
}

// Opt-in check against published release files. It never invokes an installer.
func TestGitHubReleaseFixture(t *testing.T) {
	expected := os.Getenv("OMNIKVM_TEST_GITHUB")
	if expected == "" {
		t.Skip("set OMNIKVM_TEST_GITHUB to the expected published version")
	}
	ctx := t.Context()
	c := NewClient()
	version, err := c.Latest(ctx, "0.3.3")
	if err != nil || version != expected {
		t.Fatalf("expected %q, got %q, %v", expected, version, err)
	}
	for _, system := range []string{"darwin", "windows"} {
		c.system = system
		file, digest, err := c.Download(ctx, version, t.TempDir(), func(int) {})
		if err != nil {
			t.Fatalf("%s %s: %v", system, version, err)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if sum := fmt.Sprintf("%x", sha256.Sum256(data)); sum != digest {
			t.Fatalf("digest mismatch for %s", system)
		}
		t.Logf("v%s %s SHA256 %s", version, filepath.Base(file), digest)
	}
}
