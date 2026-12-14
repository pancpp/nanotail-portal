package upgrade

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// TRUSTED_KEYS_PATH holds the public release-signing key (or a PEM bundle of
// keys for rotation) that upgrade packages must be signed with. The device
// image installs it; it is independent of the per-device JWT key, and keys
// supplied by an upgrade package or feed are never trusted.
const (
	TRUSTED_KEYS_PATH      = "/etc/ssl/nanotail/release-public.pem"
	MAX_TRUSTED_KEYS_BYTES = 64 << 10
)

// ErrNoTrustedKeys reports that no release-signing key could be loaded, so no
// upgrade package can be verified.
var ErrNoTrustedKeys = errors.New("no trusted release signing key is installed")

// TrustedKeys loads the release-signing keys from TRUSTED_KEYS_PATH.
func TrustedKeys() ([]ed25519.PublicKey, error) {
	return LoadTrustedKeys(TRUSTED_KEYS_PATH)
}

// LoadTrustedKeys reads a PEM bundle of Ed25519 public keys from path. The file
// must be a regular file (not a symlink), and neither it nor its directory may
// be writable by group or others or owned by anyone but root or this process's
// user, because whoever can change it can sign upgrades.
func LoadTrustedKeys(path string) ([]ed25519.PublicKey, error) {
	if err := checkTrustOwner(filepath.Dir(path), true); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open release signing key: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect release signing key: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > MAX_TRUSTED_KEYS_BYTES {
		return nil, fmt.Errorf("release signing key %s must be a regular file of at most 64 KiB", path)
	}
	if err := checkTrustInfo(path, info); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, MAX_TRUSTED_KEYS_BYTES+1))
	if err != nil {
		return nil, fmt.Errorf("read release signing key: %w", err)
	}
	if len(data) > MAX_TRUSTED_KEYS_BYTES {
		return nil, fmt.Errorf("release signing key %s exceeds 64 KiB", path)
	}
	keys, err := ParsePublicKeys(data)
	if err != nil {
		return nil, fmt.Errorf("release signing key %s: %w", path, err)
	}
	return keys, nil
}

func checkTrustOwner(path string, directory bool) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect release signing key directory: %w", err)
	}
	if directory && !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	return checkTrustInfo(path, info)
}

func checkTrustInfo(path string, info os.FileInfo) error {
	if info.Mode().Perm()&0022 != 0 {
		return fmt.Errorf("%s must not be writable by group or others", path)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot determine the owner of %s", path)
	}
	if stat.Uid != 0 && int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("%s must be owned by root", path)
	}
	return nil
}

// ParsePublicKeys supports a PEM bundle for deliberate release key rotation.
func ParsePublicKeys(data []byte) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for len(bytes.TrimSpace(data)) > 0 {
		if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("-----BEGIN PUBLIC KEY-----")) {
			return nil, errors.New("expected an Ed25519 public key in PKIX PEM format")
		}
		block, rest := pem.Decode(data)
		if block == nil || block.Type != "PUBLIC KEY" || len(block.Headers) != 0 {
			return nil, errors.New("invalid public key PEM")
		}
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, errors.New("invalid PKIX public key")
		}
		key, ok := parsed.(ed25519.PublicKey)
		if !ok {
			return nil, errors.New("release signing key must be Ed25519")
		}
		keys = append(keys, key)
		data = rest
	}
	if len(keys) == 0 {
		return nil, errors.New("no release public keys supplied")
	}
	return keys, nil
}

func ParsePrivateKey(data []byte) (ed25519.PrivateKey, error) {
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("-----BEGIN PRIVATE KEY-----")) {
		return nil, errors.New("expected an Ed25519 private key in PKCS8 PEM format")
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" || len(block.Headers) != 0 || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("invalid private key PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("invalid PKCS8 private key")
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("release signing key must be Ed25519")
	}
	return key, nil
}

func KeyFingerprint(key ed25519.PublicKey) string {
	digest := sha256.Sum256(key)
	return hex.EncodeToString(digest[:])
}
