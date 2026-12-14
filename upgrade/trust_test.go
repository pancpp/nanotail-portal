package upgrade

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

func TestParseReleaseKeys(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicDER, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER})
	privatePEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})
	keys, err := ParsePublicKeys(append(append([]byte(nil), publicPEM...), publicPEM...))
	if err != nil || len(keys) != 2 || !bytes.Equal(keys[0], public) {
		t.Fatalf("public key bundle did not parse: %v", err)
	}
	key, err := ParsePrivateKey(privatePEM)
	if err != nil || !bytes.Equal(key, private) {
		t.Fatalf("private key did not parse: %v", err)
	}
	for name, data := range map[string][]byte{
		"empty":         nil,
		"private":       privatePEM,
		"trailing data": append(append([]byte(nil), publicPEM...), []byte("unrecognized trust data")...),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParsePublicKeys(data); err == nil {
				t.Fatal("accepted invalid public key material")
			}
		})
	}
	if _, err := ParsePrivateKey(append(append([]byte(nil), privatePEM...), publicPEM...)); err == nil {
		t.Fatal("accepted trailing private key data")
	}
	ecdsaPrivate, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrongDER, err := x509.MarshalPKIXPublicKey(&ecdsaPrivate.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePublicKeys(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: wrongDER})); err == nil {
		t.Fatal("accepted a non-Ed25519 release key")
	}
}

func writeTrustFile(t *testing.T, data []byte) (string, string) {
	t.Helper()
	directory := filepath.Join(t.TempDir(), "nanotail")
	if err := os.Mkdir(directory, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "release-public.pem")
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	return directory, path
}

func TestLoadTrustedKeys(t *testing.T) {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})

	_, path := writeTrustFile(t, publicPEM)
	keys, err := LoadTrustedKeys(path)
	if err != nil || len(keys) != 1 || !bytes.Equal(keys[0], public) {
		t.Fatalf("LoadTrustedKeys = %d keys, %v", len(keys), err)
	}

	for name, prepare := range map[string]func(t *testing.T) string{
		"missing file": func(t *testing.T) string {
			directory, path := writeTrustFile(t, publicPEM)
			_ = directory
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			return path
		},
		"missing directory": func(t *testing.T) string {
			return filepath.Join(t.TempDir(), "absent", "release-public.pem")
		},
		"group-writable file": func(t *testing.T) string {
			_, path := writeTrustFile(t, publicPEM)
			if err := os.Chmod(path, 0664); err != nil {
				t.Fatal(err)
			}
			return path
		},
		"world-writable directory": func(t *testing.T) string {
			directory, path := writeTrustFile(t, publicPEM)
			if err := os.Chmod(directory, 0777); err != nil {
				t.Fatal(err)
			}
			return path
		},
		"symlink": func(t *testing.T) string {
			directory, path := writeTrustFile(t, publicPEM)
			link := filepath.Join(directory, "link.pem")
			if err := os.Symlink(path, link); err != nil {
				t.Fatal(err)
			}
			return link
		},
		"directory instead of file": func(t *testing.T) string {
			directory, path := writeTrustFile(t, publicPEM)
			_ = directory
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0755); err != nil {
				t.Fatal(err)
			}
			return path
		},
		"too large": func(t *testing.T) string {
			_, path := writeTrustFile(t, append(bytes.Repeat([]byte("\n"), MAX_TRUSTED_KEYS_BYTES), publicPEM...))
			return path
		},
		"not a public key": func(t *testing.T) string {
			_, path := writeTrustFile(t, []byte("not a key\n"))
			return path
		},
	} {
		t.Run(name, func(t *testing.T) {
			if keys, err := LoadTrustedKeys(prepare(t)); err == nil {
				t.Fatalf("accepted untrusted key file: %d keys", len(keys))
			}
		})
	}
}

func TestKeyRotationAndMalformedKeys(t *testing.T) {
	public, private, manifest, entries := packageFixture(t)
	oldPublic, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	data := fixtureArchive(t, private, manifest, entries, false)
	keys := []ed25519.PublicKey{nil, oldPublic, public}
	if _, err := VerifyPackage(bytes.NewReader(data), keys, "linux", "arm64"); err != nil {
		t.Fatalf("valid rotating key was not accepted: %v", err)
	}
	if _, err := VerifyPackage(bytes.NewReader(data), keys[:2], "linux", "arm64"); err == nil {
		t.Fatal("accepted a signature with no matching trust key")
	}
}
