package link

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"omnikvm/internal/wire"
)

const protocol = "omnikvm/1"

// A peer is pinned by the full certificate, never by a name or an IP address.
type pin struct {
	LocalRole string
	Device    wire.Device
	Address   string
}

func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

func saveAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".omni-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if ce := f.Close(); err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func loadIdentity(dir string) (tls.Certificate, error) {
	var empty tls.Certificate
	path := filepath.Join(dir, "identity.pem")
	text, err := os.ReadFile(path)
	if err == nil {
		return tls.X509KeyPair(text, text)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return empty, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-24 * time.Hour), NotAfter: now.AddDate(30, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		return empty, err
	}
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return empty, err
	}
	text = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	text = append(text, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk})...)
	if err = saveAtomic(path, text); err != nil {
		return empty, err
	}
	return tls.X509KeyPair(text, text)
}

func (n *Node) loadPins() error {
	data, err := os.ReadFile(n.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, &n.pins); err != nil {
		return err
	}
	if n.pins == nil {
		return errors.New("配对记录格式错误")
	}
	for id, p := range n.pins {
		if !validID(id) || p.Device.ID != id || !validRole(p.LocalRole) {
			return errors.New("配对记录无效")
		}
	}
	return nil
}

func (n *Node) savePinsLocked() error {
	data, err := json.Marshal(n.pins)
	if err != nil {
		return err
	}
	return saveAtomic(n.path, data)
}

func validID(id string) bool {
	if len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// Both endpoints prove key possession in TLS. We use private identities,
// not DNS certificates. A fresh identity cannot exchange application data
// until both humans confirm the TLS exporter code; reconnects require a pin.
func (n *Node) config(expected string) *tls.Config {
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{n.cert},
		NextProtos:             []string{protocol},
		ClientAuth:             tls.RequireAnyClientCert,
		SessionTicketsDisabled: true,
		InsecureSkipVerify:     true, // DNS validation replaced with mutual identity checks below.
		VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.NegotiatedProtocol != protocol || len(cs.PeerCertificates) != 1 {
				return errors.New("协议或证书不匹配")
			}
			crt := cs.PeerCertificates[0]
			if crt.PublicKeyAlgorithm != x509.Ed25519 || crt.CheckSignature(crt.SignatureAlgorithm, crt.RawTBSCertificate, crt.Signature) != nil {
				return errors.New("无效的设备证书")
			}
			id := fingerprint(crt.Raw)
			if id == n.id {
				return errors.New("不能连接本机")
			}
			if expected != "" && id != expected {
				return errors.New("设备身份已改变，请核对后重新配对")
			}
			return nil
		},
	}
}
