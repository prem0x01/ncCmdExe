package core

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"time"
)

// Security configures optional transport protection for TCP connections.
// The zero value means "plain TCP, listen on all interfaces", which keeps the
// classic netcat behaviour.
type Security struct {
	Bind     string // listen address (server); empty = all interfaces, or loopback in command-running modes
	BindAll  bool   // server: keep "all interfaces" for an empty Bind even in command-running modes
	TLS      bool   // wrap the connection in TLS
	CertFile string // server: PEM certificate (empty = ephemeral self-signed)
	KeyFile  string // server: PEM private key
	PSK      string // shared secret checked with an HMAC challenge/response
	Pin      string // client: expected server certificate SHA-256 fingerprint (hex)
}

const (
	authNonceLen    = 32
	handshakeBudget = 10 * time.Second
)

var errAuthFailed = errors.New("authentication failed")

// Fingerprint returns the colon-free lowercase hex SHA-256 of a DER certificate.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// serverTLSConfig loads the configured certificate or makes an ephemeral one.
func (s Security) serverTLSConfig() (*tls.Config, string, error) {
	var cert tls.Certificate
	var err error
	if s.CertFile != "" {
		cert, err = tls.LoadX509KeyPair(s.CertFile, s.KeyFile)
	} else {
		cert, err = selfSignedCert()
	}
	if err != nil {
		return nil, "", err
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		Fingerprint(cert.Certificate[0]), nil
}

func selfSignedCert() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "ncCmdExe"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// clientTLSConfig verifies the server by pinned fingerprint when Pin is set.
// Without a pin the certificate is accepted (the connection is encrypted but
// not authenticated against a man in the middle); onUnpinned reports that.
func (s Security) clientTLSConfig(onUnpinned func(fp string)) *tls.Config {
	pin := strings.ToLower(strings.ReplaceAll(s.Pin, ":", ""))
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // replaced by VerifyPeerCertificate below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("server sent no certificate")
			}
			fp := Fingerprint(raw[0])
			if pin == "" {
				if onUnpinned != nil {
					onUnpinned(fp)
				}
				return nil
			}
			if fp != pin {
				return fmt.Errorf("server certificate fingerprint %s does not match pin", fp)
			}
			return nil
		},
	}
}

// serverHandshake runs TLS (if enabled) then the PSK challenge on an accepted
// connection and returns the connection to use from then on.
func (s Security) serverHandshake(conn net.Conn, cfg *tls.Config) (net.Conn, error) {
	conn.SetDeadline(time.Now().Add(handshakeBudget)) //nolint:errcheck
	if cfg != nil {
		tc := tls.Server(conn, cfg)
		if err := tc.Handshake(); err != nil {
			return nil, fmt.Errorf("tls: %w", err)
		}
		conn = tc
	}
	if s.PSK != "" {
		if err := serverAuth(conn, s.PSK); err != nil {
			return nil, err
		}
	}
	conn.SetDeadline(time.Time{}) //nolint:errcheck
	return conn, nil
}

// clientHandshake mirrors serverHandshake.
func (s Security) clientHandshake(conn net.Conn, onUnpinned func(fp string)) (net.Conn, error) {
	conn.SetDeadline(time.Now().Add(handshakeBudget)) //nolint:errcheck
	if s.TLS {
		tc := tls.Client(conn, s.clientTLSConfig(onUnpinned))
		if err := tc.Handshake(); err != nil {
			return nil, fmt.Errorf("tls: %w", err)
		}
		conn = tc
	}
	if s.PSK != "" {
		if err := clientAuth(conn, s.PSK); err != nil {
			return nil, err
		}
	}
	conn.SetDeadline(time.Time{}) //nolint:errcheck
	return conn, nil
}

func authMAC(psk string, nonce []byte) []byte {
	m := hmac.New(sha256.New, []byte(psk))
	m.Write([]byte("ncCmdExe-auth-v1"))
	m.Write(nonce)
	return m.Sum(nil)
}

// serverAuth sends a random nonce and expects HMAC-SHA256(psk, nonce) back.
func serverAuth(conn net.Conn, psk string) error {
	nonce := make([]byte, authNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	if _, err := conn.Write(nonce); err != nil {
		return err
	}
	got := make([]byte, sha256.Size)
	if _, err := io.ReadFull(conn, got); err != nil {
		return errAuthFailed
	}
	if !hmac.Equal(got, authMAC(psk, nonce)) {
		time.Sleep(time.Second) // slow down guessing
		conn.Write([]byte{0})   //nolint:errcheck
		return errAuthFailed
	}
	_, err := conn.Write([]byte{1})
	return err
}

func clientAuth(conn net.Conn, psk string) error {
	nonce := make([]byte, authNonceLen)
	if _, err := io.ReadFull(conn, nonce); err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if _, err := conn.Write(authMAC(psk, nonce)); err != nil {
		return err
	}
	ok := make([]byte, 1)
	if _, err := io.ReadFull(conn, ok); err != nil || ok[0] != 1 {
		return errAuthFailed
	}
	return nil
}
