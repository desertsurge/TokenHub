package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func TestOIDCECDSASignaturesValidatePublicKeys(t *testing.T) {
	for _, test := range []struct {
		alg   string
		curve elliptic.Curve
		size  int
	}{
		{"ES256", elliptic.P256(), 32},
		{"ES384", elliptic.P384(), 48},
		{"ES512", elliptic.P521(), 66},
	} {
		t.Run(test.alg, func(t *testing.T) {
			privateKey, err := ecdsa.GenerateKey(test.curve, rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			key := oidcJSONWebKey{
				Kty: "EC", Crv: test.curve.Params().Name,
				X: base64.RawURLEncoding.EncodeToString(privateKey.X.Bytes()),
				Y: base64.RawURLEncoding.EncodeToString(privateKey.Y.Bytes()),
			}
			input := []byte("signed OIDC claims")
			digest, _, err := oidcHash(test.alg, input)
			if err != nil {
				t.Fatal(err)
			}
			r, s, err := ecdsa.Sign(rand.Reader, privateKey, digest)
			if err != nil {
				t.Fatal(err)
			}
			signature := make([]byte, test.size*2)
			r.FillBytes(signature[:test.size])
			s.FillBytes(signature[test.size:])
			if err := verifyOIDCSignature(test.alg, key, input, signature); err != nil {
				t.Fatalf("valid ECDSA signature rejected: %v", err)
			}
			if err := verifyOIDCSignature(test.alg, key, []byte("altered OIDC claims"), signature); err == nil {
				t.Fatal("signature accepted for altered claims")
			}
			if err := verifyOIDCSignature(test.alg, key, input, signature[1:]); err == nil {
				t.Fatal("truncated ECDSA signature accepted")
			}
			key.X = base64.RawURLEncoding.EncodeToString([]byte{0})
			key.Y = base64.RawURLEncoding.EncodeToString([]byte{0})
			if err := verifyOIDCSignature(test.alg, key, input, signature); err == nil {
				t.Fatal("public key outside the curve accepted")
			}
			key.X = base64.RawURLEncoding.EncodeToString(test.curve.Params().P.Bytes())
			if err := verifyOIDCSignature(test.alg, key, input, signature); err == nil {
				t.Fatal("out-of-range public key accepted")
			}
		})
	}
}
