// Command update-sign is a maintainer tool. Its private seed is not part
// of the desktop application, the source archive, or a GitHub release.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"omnikvm/internal/update/feed"
)

func main() {
	key := flag.String("key", "", "private seed file")
	initKey := flag.Bool("init", false, "create a new seed and print the public key")
	dir := flag.String("dir", "", "directory with the verified pkg and exe")
	version := flag.String("version", "", "release version without v")
	out := flag.String("out", feed.Metadata, "output path")
	flag.Parse()
	if *key == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*key, *initKey, *dir, *version, *out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(key string, create bool, dir, version, out string) error {
	if create {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(key, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(priv.Seed())
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			return err
		}
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
		return nil
	}
	info, err := os.Lstat(key)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != ed25519.SeedSize {
		return errors.New("expected a private 0600 Ed25519 seed file")
	}
	seed, err := os.ReadFile(key)
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("cannot read signing key")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	if base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)) != feed.PublicKey {
		return errors.New("signing key does not match embedded public key")
	}
	read := func(name string) (feed.Asset, error) {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return feed.Asset{}, err
		}
		defer f.Close()
		return feed.Inspect(f)
	}
	mac, err := read(feed.Mac)
	if err != nil {
		return err
	}
	win, err := read(feed.Windows)
	if err != nil {
		return err
	}
	data, err := feed.Sign(feed.Release{Version: version, Mac: mac, Windows: win}, priv)
	if err != nil {
		return err
	}
	if _, err = feed.Verify(data, version, feed.PublicKey); err != nil {
		return err
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}
