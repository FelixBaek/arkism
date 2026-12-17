package memory

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// oidcMetadata is the part of /.well-known/openid-configuration sign-in uses.
type oidcMetadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

type jsonWebKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// idTokenClaims are the ID token claims sign-in reads. Aud is a string or a
// list in the JSON, so it is decoded by hand.
type idTokenClaims struct {
	Iss           string          `json:"iss"`
	Sub           string          `json:"sub"`
	RawAud        json.RawMessage `json:"aud"`
	Azp           string          `json:"azp"`
	Exp           int64           `json:"exp"`
	Iat           int64           `json:"iat"`
	Nonce         string          `json:"nonce"`
	Email         string          `json:"email"`
	EmailVerified json.RawMessage `json:"email_verified"`
	raw           map[string]json.RawMessage
}

// oidcClockSkew is how far exp and iat may drift from this server's clock.
const oidcClockSkew = time.Minute

var errOIDCBadEndpoint = errors.New("oidc endpoint must be https (http only on loopback)")

// secureEndpoint accepts https URLs, and http only for loopback hosts (tests and
// an IdP on the same machine); anything else would let a network peer swap keys.
func secureEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	return u.Scheme == "http" && (host == "localhost" || ip != nil && ip.IsLoopback())
}

func (o *OIDCLogin) client() *http.Client {
	if o.HTTP != nil {
		return o.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// getJSON reads a small JSON document from a provider endpoint.
func (o *OIDCLogin) getJSON(ctx context.Context, endpoint string, v any) error {
	if !secureEndpoint(endpoint) {
		return errOIDCBadEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("Accept", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil || resp.StatusCode != http.StatusOK || json.Unmarshal(body, v) != nil {
		return ErrUnavailable
	}
	return nil
}

// discover fetches the provider metadata once and keeps it for an hour. The
// document must name the configured issuer exactly (OpenID Discovery 4.3).
func (o *OIDCLogin) discover(ctx context.Context) (oidcMetadata, error) {
	o.mu.Lock()
	if o.meta.Issuer != "" && o.now().Sub(o.metaAt) < time.Hour {
		meta := o.meta
		o.mu.Unlock()
		return meta, nil
	}
	o.mu.Unlock()
	var meta oidcMetadata
	if err := o.getJSON(ctx, strings.TrimSuffix(o.Issuer, "/")+"/.well-known/openid-configuration", &meta); err != nil {
		return oidcMetadata{}, ErrUnavailable
	}
	if meta.Issuer != o.Issuer || !secureEndpoint(meta.AuthorizationEndpoint) || !secureEndpoint(meta.TokenEndpoint) || !secureEndpoint(meta.JWKSURI) {
		return oidcMetadata{}, ErrUnavailable
	}
	o.mu.Lock()
	o.meta, o.metaAt = meta, o.now()
	o.mu.Unlock()
	return meta, nil
}

// signingKey returns the provider key named kid, fetching the key set again
// when the kid is unknown (key rotation), at most once a minute.
func (o *OIDCLogin) signingKey(ctx context.Context, jwksURI, kid string) (crypto.PublicKey, error) {
	o.mu.Lock()
	key, ok := o.keys[kid]
	fresh := o.now().Sub(o.keysAt) < time.Minute
	o.mu.Unlock()
	if ok {
		return key, nil
	}
	if fresh {
		return nil, ErrDenied
	}
	var set struct {
		Keys []jsonWebKey `json:"keys"`
	}
	if err := o.getJSON(ctx, jwksURI, &set); err != nil {
		return nil, ErrUnavailable
	}
	keys := map[string]crypto.PublicKey{}
	for _, k := range set.Keys {
		if pub, err := k.publicKey(); err == nil && (k.Use == "" || k.Use == "sig") {
			keys[k.Kid] = pub
		}
	}
	o.mu.Lock()
	o.keys, o.keysAt = keys, o.now()
	o.mu.Unlock()
	if key, ok = keys[kid]; !ok {
		return nil, ErrDenied
	}
	return key, nil
}

func b64Int(s string) (*big.Int, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) == 0 {
		return nil, ErrInvalid
	}
	return new(big.Int).SetBytes(b), nil
}

func (k jsonWebKey) publicKey() (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		return k.rsaKey()
	case "EC":
		return k.ecKey()
	}
	return nil, ErrInvalid
}

func (k jsonWebKey) rsaKey() (crypto.PublicKey, error) {
	n, err := b64Int(k.N)
	if err != nil {
		return nil, err
	}
	e, err := b64Int(k.E)
	if err != nil || !e.IsInt64() || e.Int64() < 3 || n.BitLen() < 2048 {
		return nil, ErrInvalid
	}
	return &rsa.PublicKey{N: n, E: int(e.Int64())}, nil
}

func (k jsonWebKey) ecKey() (crypto.PublicKey, error) {
	curves := map[string]elliptic.Curve{"P-256": elliptic.P256(), "P-384": elliptic.P384()}
	curve, ok := curves[k.Crv]
	if !ok {
		return nil, ErrInvalid
	}
	x, err := b64Int(k.X)
	if err != nil {
		return nil, err
	}
	y, err := b64Int(k.Y)
	if err != nil {
		return nil, err
	}
	// ecdh's parser rejects points off the curve; the ecdsa key is rebuilt from it.
	size := (curve.Params().BitSize + 7) / 8
	point := append([]byte{4}, append(x.FillBytes(make([]byte, size)), y.FillBytes(make([]byte, size))...)...)
	pub, err := ecdsa.ParseUncompressedPublicKey(curve, point)
	if err != nil {
		return nil, ErrInvalid
	}
	return pub, nil
}

// jwsAlgorithms are the only signature algorithms accepted. "none" and the
// HMAC family are refused: an HMAC key would be the shared client secret.
var jwsAlgorithms = map[string]struct {
	hash func() hash.Hash
	h    crypto.Hash
	kind string
}{
	"RS256": {sha256.New, crypto.SHA256, "rsa"}, "RS384": {sha512.New384, crypto.SHA384, "rsa"}, "RS512": {sha512.New, crypto.SHA512, "rsa"},
	"PS256": {sha256.New, crypto.SHA256, "pss"}, "PS384": {sha512.New384, crypto.SHA384, "pss"},
	"ES256": {sha256.New, crypto.SHA256, "ec"}, "ES384": {sha512.New384, crypto.SHA384, "ec"},
}

type jwsHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

func decodeJWTPart(part string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil || json.Unmarshal(raw, v) != nil {
		return ErrDenied
	}
	return nil
}

// verifyIDToken checks the signature against the provider's key set and
// returns the decoded claims; the claims themselves are checked by the caller.
func (o *OIDCLogin) verifyIDToken(ctx context.Context, jwksURI, token string) (idTokenClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(token) > 16<<10 {
		return idTokenClaims{}, ErrDenied
	}
	var head jwsHeader
	if err := decodeJWTPart(parts[0], &head); err != nil {
		return idTokenClaims{}, err
	}
	alg, ok := jwsAlgorithms[head.Alg]
	if !ok {
		return idTokenClaims{}, ErrDenied
	}
	key, err := o.signingKey(ctx, jwksURI, head.Kid)
	if err != nil {
		return idTokenClaims{}, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return idTokenClaims{}, ErrDenied
	}
	h := alg.hash()
	h.Write([]byte(parts[0] + "." + parts[1]))
	if !jwsVerify(alg.kind, alg.h, key, h.Sum(nil), sig) {
		return idTokenClaims{}, ErrDenied
	}
	var c idTokenClaims
	if decodeJWTPart(parts[1], &c) != nil || decodeJWTPart(parts[1], &c.raw) != nil {
		return idTokenClaims{}, ErrDenied
	}
	return c, nil
}

func jwsVerify(kind string, h crypto.Hash, key crypto.PublicKey, digest, sig []byte) bool {
	switch pub := key.(type) {
	case *rsa.PublicKey:
		if kind == "rsa" {
			return rsa.VerifyPKCS1v15(pub, h, digest, sig) == nil // NOSONAR: RS256 signature verification (RFC 7518 3.3), the algorithm OIDC providers sign ID tokens with; nothing is encrypted
		}
		return kind == "pss" && rsa.VerifyPSS(pub, h, digest, sig, nil) == nil
	case *ecdsa.PublicKey:
		size := (pub.Curve.Params().BitSize + 7) / 8
		if kind != "ec" || len(sig) != 2*size {
			return false
		}
		r, s := new(big.Int).SetBytes(sig[:size]), new(big.Int).SetBytes(sig[size:])
		return ecdsa.Verify(pub, digest, r, s)
	}
	return false
}

func (c idTokenClaims) audiences() []string {
	var one string
	if json.Unmarshal(c.RawAud, &one) == nil {
		return []string{one}
	}
	var many []string
	_ = json.Unmarshal(c.RawAud, &many)
	return many
}

// emailVerified reads email_verified as a boolean or the string "true", which
// some providers send.
func (c idTokenClaims) emailVerified() bool {
	var b bool
	if json.Unmarshal(c.EmailVerified, &b) == nil {
		return b
	}
	var s string
	return json.Unmarshal(c.EmailVerified, &s) == nil && strings.EqualFold(s, "true")
}

// groups reads a list-of-strings (or single string) claim.
func (c idTokenClaims) groups(claim string) []string {
	raw, ok := c.raw[claim]
	if !ok {
		return nil
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return many
	}
	var one string
	if json.Unmarshal(raw, &one) == nil && one != "" {
		return []string{one}
	}
	return nil
}

// checkClaims validates iss, aud (and azp with several audiences), exp, iat
// and, when one is expected, the nonce (OpenID Connect Core 3.1.3.7).
func (o *OIDCLogin) checkClaims(c idTokenClaims, nonce string) string {
	now := o.now()
	switch {
	case c.Iss != o.Issuer && !o.IssuerAliases[c.Iss]:
		return "wrong_issuer"
	case !o.audienceOK(c):
		return "wrong_audience"
	case c.Exp == 0 || !now.Before(time.Unix(c.Exp, 0).Add(oidcClockSkew)):
		return "expired"
	case c.Iat != 0 && time.Unix(c.Iat, 0).After(now.Add(oidcClockSkew)):
		return "issued_in_future"
	case nonce != "" && c.Nonce != nonce:
		return "wrong_nonce"
	case c.Sub == "":
		return "no_subject"
	}
	return ""
}

func (o *OIDCLogin) audienceOK(c idTokenClaims) bool {
	aud := c.audiences()
	found := false
	for _, a := range aud {
		found = found || a == o.ClientID
	}
	if len(aud) > 1 && c.Azp != o.ClientID {
		return false
	}
	return found && (c.Azp == "" || c.Azp == o.ClientID)
}
