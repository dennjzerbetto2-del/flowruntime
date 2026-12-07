package httpclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type Request struct {
	Dependency string
	Method     string
	URL        string
	Query      url.Values
	Headers    map[string]string
	Body       any
}
type Result struct {
	Status  int
	Headers map[string]string
	Body    any
}

// TransportError marks failures returned by the underlying HTTP transport.
// It is the only class of error eligible for retryOnErrors.
type TransportError struct{ Err error }

func (e *TransportError) Error() string { return e.Err.Error() }
func (e *TransportError) Unwrap() error { return e.Err }

type TLSConfig struct {
	CAFile     string
	CertFile   string
	KeyFile    string
	ServerName string
}

// DependencyPolicy controls the outbound network and TLS boundary for one
// statically configured dependency. AllowedCIDRs are explicit exceptions for
// otherwise blocked private/special-use addresses (for example a private
// service subnet or loopback in a local development environment).
type OAuth2Config struct {
	TokenURL        string
	ClientIDEnv     string
	ClientSecretEnv string
	Scopes          []string
	Audience        string
	AllowedCIDRs    []string
	CAFile          string
}

type DependencyPolicy struct {
	BaseURL      string
	AllowedCIDRs []string
	TLS          *TLSConfig
	Auth         *OAuth2Config
}

type Client struct {
	// HTTP is retained for callers that inject a custom RoundTripper in tests.
	// Production startup should use NewWithPolicies so every dependency gets
	// its own destination and TLS policy.
	HTTP             *http.Client
	dependencyHTTP   map[string]*http.Client
	dependencyOrigin map[string]string
	tokenSources     map[string]*oauthTokenSource
	strictPolicies   bool
	MaxResponseBytes int64
}

// New creates a local-development client. It permits loopback destinations so
// httptest and local mock services continue to work, while still blocking
// private RFC1918/ULA, link-local, unspecified, multicast and reserved
// destinations. Production servers must use NewWithPolicies instead.
func New() *Client {
	client, err := NewWithPolicies(map[string]DependencyPolicy{
		"__local_default__": {AllowedCIDRs: []string{"127.0.0.0/8", "::1/128"}},
	})
	if err != nil {
		panic("construct default HTTP client: " + err.Error())
	}
	client.HTTP = client.dependencyHTTP["__local_default__"]
	client.strictPolicies = false
	return client
}

// NewWithPolicies creates an isolated transport for each configured
// dependency. It does not inherit HTTP_PROXY/HTTPS_PROXY from the process
// environment: proxying would bypass the destination-IP policy.
func NewWithPolicies(policies map[string]DependencyPolicy) (*Client, error) {
	client := &Client{
		dependencyHTTP:   make(map[string]*http.Client, len(policies)),
		dependencyOrigin: make(map[string]string, len(policies)),
		tokenSources:     make(map[string]*oauthTokenSource, len(policies)),
		strictPolicies:   true,
		MaxResponseBytes: 4 << 20,
	}
	for name, policy := range policies {
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("dependency policy name must not be empty")
		}
		origin := ""
		if policy.BaseURL != "" {
			u, err := url.Parse(policy.BaseURL)
			if err != nil || u.Host == "" || u.Hostname() == "" || u.Opaque != "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(policy.BaseURL, "#") {
				return nil, fmt.Errorf("dependency %q has an invalid baseURL", name)
			}
			origin = strings.ToLower(u.Scheme + "://" + u.Host)
		}
		transport, err := newSecureTransport(policy)
		if err != nil {
			return nil, fmt.Errorf("dependency %q outbound transport: %w", name, err)
		}
		client.dependencyHTTP[name] = newHTTPClient(transport)
		client.dependencyOrigin[name] = origin
		if policy.Auth != nil {
			source, err := newOAuthTokenSource(*policy.Auth)
			if err != nil {
				return nil, fmt.Errorf("dependency %q OAuth2 initialization: %w", name, err)
			}
			client.tokenSources[name] = source
		}
	}
	return client, nil
}

func newHTTPClient(transport *http.Transport) *http.Client {
	return &http.Client{
		Transport: transport,
		Timeout:   0, // workflow/dependency contexts own the deadline.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 {
				previous := via[0].URL
				if req.URL.User != nil || req.URL.Opaque != "" || !strings.EqualFold(req.URL.Scheme, previous.Scheme) || !strings.EqualFold(req.URL.Host, previous.Host) {
					return http.ErrUseLastResponse
				}
			}
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			return nil
		},
	}
}

func newSecureTransport(policy DependencyPolicy) (*http.Transport, error) {
	allowed := make([]*net.IPNet, 0, len(policy.AllowedCIDRs))
	for _, raw := range policy.AllowedCIDRs {
		_, network, err := net.ParseCIDR(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("invalid allowed CIDR %q: %w", raw, err)
		}
		if !isNarrowDestinationException(network) {
			return nil, fmt.Errorf("allowed CIDR %q is too broad or is not a blocked special-use range", raw)
		}
		allowed = append(allowed, network)
	}

	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if policy.TLS != nil {
		if policy.TLS.ServerName != "" {
			tlsConfig.ServerName = policy.TLS.ServerName
		}
		if policy.TLS.CAFile != "" {
			pem, err := os.ReadFile(policy.TLS.CAFile)
			if err != nil {
				return nil, fmt.Errorf("read CA file: %w", err)
			}
			roots, err := x509.SystemCertPool()
			if err != nil || roots == nil {
				roots = x509.NewCertPool()
			}
			if ok := roots.AppendCertsFromPEM(pem); !ok {
				return nil, fmt.Errorf("CA file %q contains no valid certificates", policy.TLS.CAFile)
			}
			tlsConfig.RootCAs = roots
		}
		if policy.TLS.CertFile != "" || policy.TLS.KeyFile != "" {
			if policy.TLS.CertFile == "" || policy.TLS.KeyFile == "" {
				return nil, fmt.Errorf("mTLS requires both certFile and keyFile")
			}
			certificate, err := tls.LoadX509KeyPair(policy.TLS.CertFile, policy.TLS.KeyFile)
			if err != nil {
				return nil, fmt.Errorf("load client certificate/key pair: %w", err)
			}
			tlsConfig.Certificates = []tls.Certificate{certificate}
		}
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	resolver := net.DefaultResolver
	transport := &http.Transport{
		// Deliberately do not use ProxyFromEnvironment. A proxy would make the
		// actual destination invisible to the local IP policy.
		Proxy:                 nil,
		DialContext:           secureDialContext(dialer, resolver, allowed),
		TLSClientConfig:       tlsConfig,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
	return transport, nil
}

func secureDialContext(dialer *net.Dialer, resolver *net.Resolver, allowed []*net.IPNet) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("invalid outbound address: %w", err)
		}
		var ips []net.IP
		if literal := net.ParseIP(host); literal != nil {
			ips = []net.IP{literal}
		} else {
			resolved, lookupErr := resolver.LookupIPAddr(ctx, host)
			if lookupErr != nil {
				return nil, fmt.Errorf("resolve outbound host: %w", lookupErr)
			}
			for _, item := range resolved {
				ips = append(ips, item.IP)
			}
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("outbound host resolved to no IP addresses")
		}

		// Reject the entire answer set if any result is prohibited. This avoids
		// choosing a public answer while a rebinding/private answer is present.
		if err := validateResolvedIPs(ips, allowed); err != nil {
			return nil, err
		}

		var lastErr error
		for _, ip := range ips {
			ip = normalizeIP(ip)
			if strings.HasSuffix(network, "4") && ip.To4() == nil {
				continue
			}
			if strings.HasSuffix(network, "6") && ip.To4() != nil {
				continue
			}
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("no resolved IP address matches network %q", network)
	}
}

// validateResolvedIPs enforces policy against every DNS answer, not just the
// address eventually selected by the dialer. Mixed public/private answers are
// rejected as a set to prevent DNS-rebinding and answer-order bypasses.
func validateResolvedIPs(ips []net.IP, allowed []*net.IPNet) error {
	if len(ips) == 0 {
		return fmt.Errorf("outbound host resolved to no IP addresses")
	}
	for _, ip := range ips {
		if !isDestinationAllowed(ip, allowed) {
			if isMetadataDestinationIP(ip) {
				return fmt.Errorf("outbound destination IP %s is blocked by metadata protection", ip.String())
			}
			return fmt.Errorf("outbound destination IP %s is blocked by network policy", ip.String())
		}
	}
	return nil
}

// normalizeIP converts IPv4-mapped IPv6 addresses to their 4-byte IPv4 form.
// net.IP has no Unmap method (that method belongs to net/netip.Addr).
func normalizeIP(ip net.IP) net.IP {
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip
}

func isNarrowDestinationException(candidate *net.IPNet) bool {
	if candidate == nil {
		return false
	}
	parents := []string{
		"0.0.0.0/8", "10.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4",
		"240.0.0.0/4", "100.64.0.0/10", "::/128", "::1/128", "fc00::/7",
		"fe80::/10", "ff00::/8", "2001:db8::/32",
	}
	candidatePrefix, candidateBits := candidate.Mask.Size()
	for _, raw := range parents {
		_, parent, _ := net.ParseCIDR(raw)
		parentPrefix, parentBits := parent.Mask.Size()
		if candidateBits == parentBits && candidatePrefix >= parentPrefix && parent.Contains(candidate.IP) {
			return true
		}
	}
	return false
}

func isDestinationAllowed(ip net.IP, allowed []*net.IPNet) bool {
	if isMetadataDestinationIP(ip) {
		return false
	}
	return !blockedDestinationIP(ip) || matchesAllowedCIDR(ip, allowed)
}

func isMetadataDestinationIP(ip net.IP) bool {
	ip = normalizeIP(ip)
	metadata := []string{
		"169.254.169.254", // AWS, Azure, GCP and several other cloud IMDS endpoints
		"169.254.170.2",   // ECS task credentials endpoint
		"169.254.170.23",  // EKS pod identity agent endpoint
		"100.100.100.200", // Alibaba Cloud metadata endpoint
		"fd00:ec2::254",   // AWS IPv6 IMDS endpoint
	}
	for _, raw := range metadata {
		if ip.Equal(net.ParseIP(raw)) {
			return true
		}
	}
	return false
}

func blockedDestinationIP(ip net.IP) bool {
	ip = normalizeIP(ip)
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	reserved := []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24",
		"198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32",
	}
	for _, raw := range reserved {
		_, network, _ := net.ParseCIDR(raw)
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func matchesAllowedCIDR(ip net.IP, allowed []*net.IPNet) bool {
	ip = normalizeIP(ip)
	for _, network := range allowed {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func (c *Client) Do(ctx context.Context, in Request) (Result, error) {
	target, err := url.Parse(in.URL)
	if err != nil {
		return Result{}, fmt.Errorf("parse upstream URL: %w", err)
	}
	if target.Host == "" || target.Hostname() == "" || target.Opaque != "" || target.User != nil || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" || strings.Contains(in.URL, "#") || (target.Scheme != "http" && target.Scheme != "https") {
		return Result{}, fmt.Errorf("upstream URL violates outbound URL policy")
	}
	spanName := "HTTP " + strings.ToUpper(in.Method)
	if in.Dependency != "" {
		spanName += " " + in.Dependency
	}
	ctx, span := otel.Tracer("github.com/flowruntime/flowruntime/httpclient").Start(ctx, spanName,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("http.request.method", strings.ToUpper(in.Method)),
			attribute.String("server.address", target.Hostname()),
			attribute.String("flow.dependency", in.Dependency),
		),
	)
	defer span.End()

	h := c.HTTP
	if dependencyClient, ok := c.dependencyHTTP[in.Dependency]; ok {
		h = dependencyClient
		if expectedOrigin := c.dependencyOrigin[in.Dependency]; expectedOrigin != "" {
			actualOrigin := strings.ToLower(target.Scheme + "://" + target.Host)
			if actualOrigin != expectedOrigin {
				return Result{}, fmt.Errorf("upstream URL origin does not match configured dependency %q", in.Dependency)
			}
		}
	} else if c.strictPolicies {
		return Result{}, fmt.Errorf("no outbound security policy configured for dependency %q", in.Dependency)
	}
	if h == nil {
		h = http.DefaultClient
	}

	q := target.Query()
	for k, values := range in.Query {
		for _, v := range values {
			q.Add(k, v)
		}
	}
	target.RawQuery = q.Encode()
	var body io.Reader
	if in.Body != nil {
		data, err := json.Marshal(in.Body)
		if err != nil {
			span.SetAttributes(attribute.String("exception.type", fmt.Sprintf("%T", err)))
			span.SetStatus(codes.Error, "encode upstream request body")
			return Result{}, fmt.Errorf("encode upstream body: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, strings.ToUpper(in.Method), target.String(), body)
	if err != nil {
		span.SetAttributes(attribute.String("exception.type", fmt.Sprintf("%T", err)))
		span.SetStatus(codes.Error, "build upstream request")
		return Result{}, err
	}
	for k, v := range in.Headers {
		req.Header.Set(k, v)
	}
	if source, ok := c.tokenSources[in.Dependency]; ok {
		token, tokenErr := source.Token(ctx)
		if tokenErr != nil {
			return Result{}, fmt.Errorf("obtain OAuth2 access token for dependency %q: %w", in.Dependency, tokenErr)
		}
		// OAuth2 policy is authoritative: a workflow-provided Authorization
		// header cannot override or spoof the dependency's configured identity.
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if in.Body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	// Propagate the active workflow/step span to the downstream service.
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	resp, err := h.Do(req)
	if err != nil {
		span.SetAttributes(attribute.String("exception.type", fmt.Sprintf("%T", err)))
		span.SetStatus(codes.Error, "upstream transport error")
		var opErr *net.OpError
		if errors.As(err, &opErr) {
			return Result{}, &TransportError{Err: err}
		}
		return Result{}, err
	}
	defer resp.Body.Close()
	limit := c.MaxResponseBytes
	if limit <= 0 {
		limit = 4 << 20
	}
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode >= 500 {
		span.SetStatus(codes.Error, http.StatusText(resp.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		span.SetAttributes(attribute.String("exception.type", fmt.Sprintf("%T", err)))
		span.SetStatus(codes.Error, "read upstream response")
		return Result{}, fmt.Errorf("read upstream response: %w", err)
	}
	if int64(len(raw)) > limit {
		err := fmt.Errorf("upstream response exceeds %d bytes", limit)
		span.SetAttributes(attribute.String("exception.type", fmt.Sprintf("%T", err)))
		span.SetStatus(codes.Error, "upstream response too large")
		return Result{}, err
	}
	headers := map[string]string{}
	for k, v := range resp.Header {
		if len(v) > 0 {
			headers[k] = v[0]
		}
	}
	var decoded any
	if len(raw) > 0 {
		if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "json") {
			if err := json.Unmarshal(raw, &decoded); err != nil {
				span.SetAttributes(attribute.String("exception.type", fmt.Sprintf("%T", err)))
				span.SetStatus(codes.Error, "decode upstream JSON response")
				return Result{}, fmt.Errorf("decode upstream JSON response: %w", err)
			}
		} else {
			decoded = string(raw)
		}
	}
	return Result{Status: resp.StatusCode, Headers: headers, Body: decoded}, nil
}
