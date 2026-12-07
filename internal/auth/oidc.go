package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Config defines the trusted OIDC issuer and the API audience.
type Config struct {
	Issuer         string
	Audience       string
	RequiredScopes []string
	HTTPClient     *http.Client
	CacheTTL       time.Duration
	ClockSkew      time.Duration
}

type Validator struct {
	issuer, audience, jwksURL string
	scopes                    []string
	client                    *http.Client
	ttl, skew                 time.Duration
	mu                        sync.RWMutex
	keys                      map[string]*rsa.PublicKey
	expires                   time.Time
	refreshMu                 sync.Mutex
	unknownRefreshAt          time.Time
}

type discoveryDocument struct {
	Issuer  string `json:"issuer"`
	JWKSURI string `json:"jwks_uri"`
}
type jwksDocument struct {
	Keys []struct {
		Kty string `json:"kty"`
		Use string `json:"use"`
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		N   string `json:"n"`
		E   string `json:"e"`
	} `json:"keys"`
}
type tokenClaims struct {
	Issuer    string          `json:"iss"`
	Subject   string          `json:"sub"`
	Audience  json.RawMessage `json:"aud"`
	Expires   int64           `json:"exp"`
	NotBefore int64           `json:"nbf"`
	IssuedAt  int64           `json:"iat"`
	Scope     string          `json:"scope"`
	Scopes    []string        `json:"scp"`
}
type Principal struct {
	Subject string
	Scopes  []string
	Claims  map[string]any
}
type principalKey struct{}

func NewOIDC(ctx context.Context, cfg Config) (*Validator, error) {
	issuer := strings.TrimSpace(cfg.Issuer)
	if issuer == "" || strings.TrimSpace(cfg.Audience) == "" {
		return nil, errors.New("OIDC issuer and audience are required")
	}
	if err := requireHTTPS(issuer); err != nil {
		return nil, fmt.Errorf("OIDC issuer: %w", err)
	}
	// OIDC discovery and JWKS endpoints are security-sensitive trust inputs.
	// Never inherit a caller-supplied redirect policy: even a custom client
	// must not follow redirects to a different authority or downgrade HTTPS.
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	if cfg.HTTPClient != nil {
		clientCopy := *cfg.HTTPClient
		clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		if clientCopy.Timeout <= 0 {
			clientCopy.Timeout = 5 * time.Second
		}
		client = &clientCopy
	}
	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	skew := cfg.ClockSkew
	if skew <= 0 {
		skew = 30 * time.Second
	}
	v := &Validator{issuer: issuer, audience: strings.TrimSpace(cfg.Audience), scopes: append([]string(nil), cfg.RequiredScopes...), client: client, ttl: ttl, skew: skew}
	var discovery discoveryDocument
	if err := getJSON(ctx, client, strings.TrimRight(issuer, "/")+"/.well-known/openid-configuration", &discovery); err != nil {
		return nil, fmt.Errorf("OIDC discovery: %w", err)
	}
	if discovery.Issuer != issuer {
		return nil, errors.New("OIDC discovery issuer does not match configured issuer")
	}
	if err := requireHTTPS(discovery.JWKSURI); err != nil {
		return nil, fmt.Errorf("OIDC jwks_uri: %w", err)
	}
	v.jwksURL = discovery.JWKSURI
	if err := v.refresh(ctx); err != nil {
		return nil, fmt.Errorf("load OIDC signing keys: %w", err)
	}
	return v, nil
}

func requireHTTPS(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("must be an absolute HTTPS URL without userinfo")
	}
	return nil
}
func getJSON(ctx context.Context, client *http.Client, target string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("endpoint returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return errors.New("OIDC metadata response exceeds 1 MiB")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return err
	}
	return nil
}
func (v *Validator) refresh(ctx context.Context) error {
	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()
	v.mu.RLock()
	stillFresh := len(v.keys) > 0 && time.Now().Before(v.expires)
	v.mu.RUnlock()
	if stillFresh {
		return nil
	}
	return v.refreshLocked(ctx)
}

func (v *Validator) refreshForUnknownKey(ctx context.Context) error {
	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()
	if !v.unknownRefreshAt.IsZero() && time.Since(v.unknownRefreshAt) < 30*time.Second {
		return nil
	}
	v.unknownRefreshAt = time.Now()
	return v.refreshLocked(ctx)
}

func (v *Validator) refreshLocked(ctx context.Context) error {
	var doc jwksDocument
	if err := getJSON(ctx, v.client, v.jwksURL, &doc); err != nil {
		return err
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "RS256") || k.Kid == "" {
			continue
		}
		nb, e1 := base64.RawURLEncoding.DecodeString(k.N)
		eb, e2 := base64.RawURLEncoding.DecodeString(k.E)
		if e1 != nil || e2 != nil || len(eb) == 0 || len(eb) > 4 {
			continue
		}
		exponent := 0
		for _, b := range eb {
			exponent = exponent<<8 | int(b)
		}
		modulus := new(big.Int).SetBytes(nb)
		if exponent < 3 || exponent%2 == 0 || modulus.BitLen() < 2048 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: modulus, E: exponent}
	}
	if len(keys) == 0 {
		return errors.New("JWKS contains no usable RS256 RSA signing keys")
	}
	v.mu.Lock()
	v.keys = keys
	v.expires = time.Now().Add(v.ttl)
	v.mu.Unlock()
	return nil
}

func (v *Validator) Validate(ctx context.Context, raw string) (*Principal, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed JWT")
	}
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("malformed JWT header")
	}
	var header struct {
		Alg  string   `json:"alg"`
		Kid  string   `json:"kid"`
		Typ  string   `json:"typ"`
		Crit []string `json:"crit"`
		B64  *bool    `json:"b64"`
	}
	if json.Unmarshal(hb, &header) != nil || header.Alg != "RS256" || header.Kid == "" || len(header.Crit) != 0 || (header.B64 != nil && !*header.B64) {
		return nil, errors.New("unsupported JWT header")
	}
	key, ok := v.key(header.Kid)
	if !ok {
		if err := v.refreshForUnknownKey(ctx); err != nil {
			return nil, errors.New("unable to refresh OIDC signing keys")
		}
		key, ok = v.key(header.Kid)
		if !ok {
			return nil, errors.New("unknown JWT signing key")
		}
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("malformed JWT signature")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return nil, errors.New("invalid JWT signature")
	}
	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("malformed JWT claims")
	}
	var claims tokenClaims
	if err := json.Unmarshal(pb, &claims); err != nil {
		return nil, errors.New("malformed JWT claims")
	}
	now := time.Now()
	if claims.Issuer != v.issuer || claims.Subject == "" || claims.Expires == 0 || now.After(time.Unix(claims.Expires, 0).Add(v.skew)) {
		return nil, errors.New("JWT issuer, subject or expiration is invalid")
	}
	if claims.NotBefore > 0 && now.Add(v.skew).Before(time.Unix(claims.NotBefore, 0)) {
		return nil, errors.New("JWT is not yet valid")
	}
	if claims.IssuedAt > 0 && now.Add(v.skew).Before(time.Unix(claims.IssuedAt, 0)) {
		return nil, errors.New("JWT issued-at time is in the future")
	}
	if !hasAudience(claims.Audience, v.audience) {
		return nil, errors.New("JWT audience is invalid")
	}
	scopes := strings.Fields(claims.Scope)
	scopes = append(scopes, claims.Scopes...)
	scopeSet := map[string]bool{}
	for _, s := range scopes {
		scopeSet[s] = true
	}
	for _, required := range v.scopes {
		if !scopeSet[required] {
			return nil, fmt.Errorf("required scope %q is missing", required)
		}
	}
	var generic map[string]any
	_ = json.Unmarshal(pb, &generic)
	return &Principal{Subject: claims.Subject, Scopes: scopes, Claims: generic}, nil
}
func (v *Validator) key(kid string) (*rsa.PublicKey, bool) {
	v.mu.RLock()
	key, ok := v.keys[kid]
	expired := time.Now().After(v.expires)
	v.mu.RUnlock()
	if expired {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := v.refresh(ctx); err != nil {
			return nil, false
		}
		v.mu.RLock()
		key, ok = v.keys[kid]
		v.mu.RUnlock()
	}
	return key, ok
}
func hasAudience(raw json.RawMessage, want string) bool {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one == want
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		for _, v := range many {
			if v == want {
				return true
			}
		}
	}
	return false
}
func (v *Validator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health/live" || r.URL.Path == "/health/ready" {
			next.ServeHTTP(w, r)
			return
		}
		header := r.Header.Get("Authorization")
		if len(header) > 16<<10 || !strings.HasPrefix(header, "Bearer ") {
			unauthorized(w)
			return
		}
		principal, err := v.Validate(r.Context(), strings.TrimSpace(strings.TrimPrefix(header, "Bearer ")))
		if err != nil {
			unauthorized(w)
			return
		}
		// Do not expose the bearer credential to workflow expressions or downstream header mappings.
		clean := r.Clone(context.WithValue(r.Context(), principalKey{}, principal))
		clean.Header = r.Header.Clone()
		clean.Header.Del("Authorization")
		next.ServeHTTP(w, clean)
	})
}
func FromContext(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(*Principal)
	return p, ok
}
func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="flowruntime", error="invalid_token"`)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
}

// ParseScopes parses a whitespace- or comma-separated scope list.
func ParseScopes(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' })
	out := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, s := range fields {
		if s != "" && !seen[s] {
			out = append(out, s)
			seen[s] = true
		}
	}
	return out
}
