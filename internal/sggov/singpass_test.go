package sggov

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSingpassJWKS(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		der, _ := x509.MarshalECPrivateKey(k)
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Setenv("SINGPASS_SIG_KEY_FILE", "")
	t.Setenv("SINGPASS_ENC_KEY_FILE", "")
	if k, err := SingpassKeysFromEnv(); k != nil || err != nil {
		t.Fatalf("unconfigured: %v %v", k, err)
	}
	t.Setenv("SINGPASS_SIG_KEY_FILE", write("sig.pem"))
	if _, err := SingpassKeysFromEnv(); err == nil {
		t.Fatal("want error without encryption key")
	}
	t.Setenv("SINGPASS_ENC_KEY_FILE", write("enc.pem"))
	t.Setenv("SINGPASS_SIG_KID", "hp-sig-1")
	t.Setenv("SINGPASS_ENC_KID", "hp-enc-1")
	k, err := SingpassKeysFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(k.JWKS())
	s := string(b)
	for _, want := range []string{`"use":"sig"`, `"alg":"ES256"`, `"use":"enc"`, `"alg":"ECDH-ES+A256KW"`, `"kid":"hp-sig-1"`, `"kid":"hp-enc-1"`} {
		if !strings.Contains(s, want) {
			t.Errorf("JWKS missing %s: %s", want, s)
		}
	}
	if strings.Contains(s, `"d"`) {
		t.Fatal("JWKS leaks the private key")
	}
}
