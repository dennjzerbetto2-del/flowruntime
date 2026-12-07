package httpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type oauthTokenSource struct {
	mu        sync.Mutex
	config    OAuth2Config
	client    *http.Client
	token     string
	expiresAt time.Time
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

func newOAuthTokenSource(config OAuth2Config) (*oauthTokenSource, error) {
	if strings.TrimSpace(config.TokenURL) == "" || strings.TrimSpace(config.ClientIDEnv) == "" || strings.TrimSpace(config.ClientSecretEnv) == "" {
		return nil, fmt.Errorf("tokenURL, clientIDEnv and clientSecretEnv are required")
	}
	clientID, okID := os.LookupEnv(config.ClientIDEnv)
	secret, okSecret := os.LookupEnv(config.ClientSecretEnv)
	if !okID || strings.TrimSpace(clientID) == "" || !okSecret || secret == "" {
		return nil, fmt.Errorf("OAuth2 credential environment variables are missing or empty")
	}
	u, err := url.Parse(config.TokenURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(config.TokenURL, "#") {
		return nil, fmt.Errorf("tokenURL must be an absolute HTTPS URL without userinfo or fragment")
	}
	transport, err := newSecureTransport(DependencyPolicy{
		AllowedCIDRs: config.AllowedCIDRs,
		TLS:          &TLSConfig{CAFile: config.CAFile},
	})
	if err != nil {
		return nil, fmt.Errorf("token endpoint transport: %w", err)
	}
	return &oauthTokenSource{config: config, client: newHTTPClient(transport)}, nil
}

func (s *oauthTokenSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.token != "" && now.Add(30*time.Second).Before(s.expiresAt) {
		return s.token, nil
	}

	clientID := os.Getenv(s.config.ClientIDEnv)
	secret := os.Getenv(s.config.ClientSecretEnv)
	if clientID == "" || secret == "" {
		return "", fmt.Errorf("OAuth2 credential environment variables are missing or empty")
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	if len(s.config.Scopes) > 0 {
		form.Set("scope", strings.Join(s.config.Scopes, " "))
	}
	if s.config.Audience != "" {
		form.Set("audience", s.config.Audience)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.config.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build token request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(clientID, secret)
	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("token endpoint request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024+1))
	if err != nil {
		return "", fmt.Errorf("read token endpoint response")
	}
	if len(body) > 64*1024 {
		return "", fmt.Errorf("token endpoint response exceeds 64 KiB")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("token endpoint returned HTTP %d", resp.StatusCode)
	}
	var result tokenResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("decode token endpoint response")
	}
	if result.AccessToken == "" || len(result.AccessToken) > 16*1024 {
		return "", fmt.Errorf("token endpoint returned an invalid access_token")
	}
	if !strings.EqualFold(result.TokenType, "Bearer") {
		return "", fmt.Errorf("token endpoint returned unsupported or missing token_type")
	}
	if result.ExpiresIn <= 0 || result.ExpiresIn > int64((365*24*time.Hour)/time.Second) {
		return "", fmt.Errorf("token endpoint must return a positive expires_in")
	}
	s.token = result.AccessToken
	s.expiresAt = now.Add(time.Duration(result.ExpiresIn) * time.Second)
	return s.token, nil
}
