package sggov

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
)

// SingpassKeys are the operator's keys registered with the Singpass
// Developer Portal for Myinfo (v5): an ES256 signing key for client
// assertions and an ECDH-ES+A256KW key Singpass encrypts the ID token and
// userinfo to. Only the public halves are ever served.
type SingpassKeys struct {
	SigKID, EncKID string
	Sig, Enc       *ecdsa.PrivateKey
}

// SingpassKeysFromEnv loads SINGPASS_SIG_KEY_FILE / SINGPASS_SIG_KID and
// SINGPASS_ENC_KEY_FILE / SINGPASS_ENC_KID (EC P-256 PEM). It returns nil,
// nil when Singpass is not configured.
func SingpassKeysFromEnv() (*SingpassKeys, error) {
	sigFile, encFile := os.Getenv("SINGPASS_SIG_KEY_FILE"), os.Getenv("SINGPASS_ENC_KEY_FILE")
	if sigFile == "" && encFile == "" {
		return nil, nil
	}
	if sigFile == "" || encFile == "" {
		return nil, errors.New("singpass: set both SINGPASS_SIG_KEY_FILE and SINGPASS_ENC_KEY_FILE (Singpass needs a signing and an encryption key)")
	}
	k := &SingpassKeys{SigKID: os.Getenv("SINGPASS_SIG_KID"), EncKID: os.Getenv("SINGPASS_ENC_KID")}
	if k.SigKID == "" || k.EncKID == "" || k.SigKID == k.EncKID {
		return nil, errors.New("singpass: set distinct SINGPASS_SIG_KID and SINGPASS_ENC_KID")
	}
	var err error
	if k.Sig, err = readP256(sigFile); err != nil {
		return nil, fmt.Errorf("singpass signing key: %w", err)
	}
	if k.Enc, err = readP256(encFile); err != nil {
		return nil, fmt.Errorf("singpass encryption key: %w", err)
	}
	return k, nil
}

func readP256(path string) (*ecdsa.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, _ := pem.Decode(raw)
	if b == nil {
		return nil, errors.New("not PEM")
	}
	if k, err := x509.ParseECPrivateKey(b.Bytes); err == nil && k.Curve == elliptic.P256() {
		return k, nil
	}
	pk, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return nil, err
	}
	ec, ok := pk.(*ecdsa.PrivateKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("must be an EC P-256 key")
	}
	return ec, nil
}

// JWKS is the public key set to register on the Singpass Developer Portal
// (JWKS endpoint option). It never contains the private "d" value.
func (k *SingpassKeys) JWKS() map[string]any {
	pad := func(n *big.Int) string {
		b := make([]byte, 32)
		n.FillBytes(b)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	jwk := func(pub ecdsa.PublicKey, kid, use, alg string) map[string]string {
		return map[string]string{"kty": "EC", "crv": "P-256", "use": use, "alg": alg, "kid": kid, "x": pad(pub.X), "y": pad(pub.Y)}
	}
	return map[string]any{"keys": []map[string]string{
		jwk(k.Sig.PublicKey, k.SigKID, "sig", "ES256"),
		jwk(k.Enc.PublicKey, k.EncKID, "enc", "ECDH-ES+A256KW"),
	}}
}

// RegisterSingpassJWKS serves GET /public/singpass/jwks.json when keys are
// configured. Singpass caches it and needs an answer within 3 seconds.
func RegisterSingpassJWKS(api *gin.RouterGroup, k *SingpassKeys) {
	if k == nil {
		return
	}
	set := k.JWKS()
	api.GET("/public/singpass/jwks.json", func(c *gin.Context) {
		c.Header("Cache-Control", "public, max-age=300")
		c.JSON(http.StatusOK, set)
	})
}
