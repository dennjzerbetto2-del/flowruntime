package httpclient

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestDoMarksNetworkFailuresAsTransportErrors(t *testing.T) {
	client := &Client{HTTP: &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	})}}
	_, err := client.Do(context.Background(), Request{Method: http.MethodGet, URL: "http://service.local/resource"})
	var transportErr *TransportError
	if !errors.As(err, &transportErr) {
		t.Fatalf("expected TransportError, got %T: %v", err, err)
	}
}

func TestDoDoesNotMarkNonNetworkClientErrorsAsRetryable(t *testing.T) {
	client := &Client{HTTP: &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("local transport configuration error")
	})}}
	_, err := client.Do(context.Background(), Request{Method: http.MethodGet, URL: "http://service.local/resource"})
	var transportErr *TransportError
	if errors.As(err, &transportErr) {
		t.Fatal("non-network client error must not be retryable")
	}
	if err == nil || !strings.Contains(err.Error(), "local transport configuration error") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDoPropagatesW3CTraceContext(t *testing.T) {
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	defer otel.SetTextMapPropagator(previous)

	traceID, err := trace.TraceIDFromHex("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	spanID, err := trace.SpanIDFromHex("0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	spanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled, Remote: true,
	})
	ctx := trace.ContextWithSpanContext(context.Background(), spanContext)

	client := &Client{HTTP: &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		if got, want := request.Header.Get("traceparent"), "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"; got != want {
			t.Errorf("traceparent=%q, want %q", got, want)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})}}
	if _, err := client.Do(ctx, Request{Dependency: "catalog", Method: http.MethodGet, URL: "http://catalog.local/items"}); err != nil {
		t.Fatal(err)
	}
}

func TestSecurePolicyBlocksLoopbackByDefault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client, err := NewWithPolicies(map[string]DependencyPolicy{
		"local": {BaseURL: server.URL},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Do(context.Background(), Request{Dependency: "local", Method: http.MethodGet, URL: server.URL + "/health"})
	if err == nil || !strings.Contains(err.Error(), "blocked by network policy") {
		t.Fatalf("expected loopback policy rejection, got %v", err)
	}
}

func TestSecurePolicyAllowsExplicitCIDRException(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client, err := NewWithPolicies(map[string]DependencyPolicy{
		"local": {BaseURL: server.URL, AllowedCIDRs: []string{"127.0.0.0/8"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Do(context.Background(), Request{Dependency: "local", Method: http.MethodGet, URL: server.URL + "/health"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != http.StatusNoContent {
		t.Fatalf("status=%d, want %d", result.Status, http.StatusNoContent)
	}
}

func TestSecureClientRejectsOriginMismatch(t *testing.T) {
	client, err := NewWithPolicies(map[string]DependencyPolicy{
		"catalog": {BaseURL: "https://catalog.example.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Do(context.Background(), Request{
		Dependency: "catalog", Method: http.MethodGet, URL: "https://other.example.test/items",
	})
	if err == nil || !strings.Contains(err.Error(), "origin does not match") {
		t.Fatalf("expected origin mismatch, got %v", err)
	}
}

func TestBlockedDestinationIP(t *testing.T) {
	cases := []struct {
		ip      string
		blocked bool
	}{
		{"127.0.0.1", true},
		{"169.254.169.254", true},
		{"0.0.0.0", true},
		{"224.0.0.1", true},
		{"100.64.0.1", true},
		{"192.0.2.1", true},
		{"10.1.2.3", true},
		{"172.20.1.1", true},
		{"192.168.1.1", true},
		{"fd12:3456::1", true},
		{"2001:db8::1", true},
		{"2606:4700:4700::1111", false},
	}
	for _, tc := range cases {
		t.Run(tc.ip, func(t *testing.T) {
			got := blockedDestinationIP(net.ParseIP(tc.ip))
			if got != tc.blocked {
				t.Fatalf("blockedDestinationIP(%s)=%v, want %v", tc.ip, got, tc.blocked)
			}
		})
	}
}

func TestSecureTransportRequiresValidTLSFiles(t *testing.T) {
	_, err := NewWithPolicies(map[string]DependencyPolicy{
		"catalog": {BaseURL: "https://catalog.example.test", TLS: &TLSConfig{CAFile: "/does/not/exist/ca.pem"}},
	})
	if err == nil || !strings.Contains(err.Error(), "read CA file") {
		t.Fatalf("expected CA file error, got %v", err)
	}

	_, err = NewWithPolicies(map[string]DependencyPolicy{
		"catalog": {BaseURL: "https://catalog.example.test", TLS: &TLSConfig{CertFile: "/tmp/client.crt"}},
	})
	if err == nil || !strings.Contains(err.Error(), "requires both certFile and keyFile") {
		t.Fatalf("expected mTLS pair error, got %v", err)
	}
}

func TestSecurePolicyBlocksLoopbackResolvedFromHostname(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "http://localhost:" + port
	client, err := NewWithPolicies(map[string]DependencyPolicy{"local": {BaseURL: baseURL}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Do(context.Background(), Request{Dependency: "local", Method: http.MethodGet, URL: baseURL + "/health"})
	if err == nil || !strings.Contains(err.Error(), "blocked by network policy") {
		t.Fatalf("expected DNS-resolved loopback rejection, got %v", err)
	}
}

func TestSecureTransportRejectsBroadCIDR(t *testing.T) {
	_, err := NewWithPolicies(map[string]DependencyPolicy{
		"catalog": {BaseURL: "https://catalog.example.test", AllowedCIDRs: []string{"0.0.0.0/0"}},
	})
	if err == nil || !strings.Contains(err.Error(), "too broad") {
		t.Fatalf("expected broad CIDR rejection, got %v", err)
	}
}

func TestSecureClientRejectsMissingDependencyPolicy(t *testing.T) {
	client, err := NewWithPolicies(map[string]DependencyPolicy{
		"catalog": {BaseURL: "https://catalog.example.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Do(context.Background(), Request{
		Dependency: "payments", Method: http.MethodGet, URL: "https://payments.example.test/items",
	})
	if err == nil || !strings.Contains(err.Error(), "no outbound security policy") {
		t.Fatalf("expected missing policy rejection, got %v", err)
	}
}

func TestSecureClientDoesNotFollowCrossOriginRedirect(t *testing.T) {
	var secondServerCalled bool
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondServerCalled = true
		w.WriteHeader(http.StatusNoContent)
	}))
	defer second.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", second.URL+"/target")
		w.WriteHeader(http.StatusFound)
	}))
	defer first.Close()

	client, err := NewWithPolicies(map[string]DependencyPolicy{
		"first": {BaseURL: first.URL, AllowedCIDRs: []string{"127.0.0.0/8"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Do(context.Background(), Request{Dependency: "first", Method: http.MethodGet, URL: first.URL + "/start"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != http.StatusFound {
		t.Fatalf("status=%d, want redirect response %d", result.Status, http.StatusFound)
	}
	if secondServerCalled {
		t.Fatal("cross-origin redirect target was contacted")
	}
}

func TestSecureTransportRequiresTLS12(t *testing.T) {
	transport, err := newSecureTransport(DependencyPolicy{BaseURL: "https://catalog.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	defer transport.CloseIdleConnections()
	if transport.TLSClientConfig == nil || transport.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("TLS minimum version=%v, want TLS 1.2", transport.TLSClientConfig)
	}
	if transport.Proxy != nil {
		t.Fatal("secure transport must not inherit environment proxy settings")
	}
}

func TestPrivateDestinationRequiresExplicitCIDR(t *testing.T) {
	ip := net.ParseIP("10.20.1.25")
	if !blockedDestinationIP(ip) {
		t.Fatal("private destination must be blocked by default")
	}
	_, allowed, err := net.ParseCIDR("10.20.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	if !matchesAllowedCIDR(ip, []*net.IPNet{allowed}) {
		t.Fatal("explicit service CIDR should allow the private destination")
	}
	if _, err := NewWithPolicies(map[string]DependencyPolicy{
		"catalog": {BaseURL: "http://catalog.internal", AllowedCIDRs: []string{"10.20.0.0/16"}},
	}); err != nil {
		t.Fatalf("specific private service CIDR rejected: %v", err)
	}
}

func TestSecurePolicyAllowsResolvedLoopbackWithExplicitCIDR(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "http://localhost:" + port
	client, err := NewWithPolicies(map[string]DependencyPolicy{
		"local": {BaseURL: baseURL, AllowedCIDRs: []string{"127.0.0.0/8", "::1/128"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Do(context.Background(), Request{Dependency: "local", Method: http.MethodGet, URL: baseURL + "/health"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != http.StatusNoContent {
		t.Fatalf("status=%d, want %d", result.Status, http.StatusNoContent)
	}
}

func TestSecureTransportSupportsPrivateCAAndMutualTLS(t *testing.T) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "FlowRuntime test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caPEM) {
		t.Fatal("failed to create test CA pool")
	}

	serverPair := createTestCertificate(t, caCert, caKey, now, "catalog.internal.test", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, []net.IP{net.ParseIP("127.0.0.1")})
	clientPair := createTestCertificate(t, caCert, caKey, now, "flowruntime-client", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, nil)

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	serverCertificate, err := tls.X509KeyPair(serverPair.CertificatePEM, serverPair.PrivateKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCertificate}, ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs: caPool, MinVersion: tls.VersionTLS12,
	}
	server.StartTLS()
	defer server.Close()

	dir := t.TempDir()
	caPath := dir + "/ca.pem"
	clientCertPath := dir + "/client.pem"
	clientKeyPath := dir + "/client-key.pem"
	writeTestFile(t, caPath, caPEM)
	writeTestFile(t, clientCertPath, clientPair.CertificatePEM)
	writeTestFile(t, clientKeyPath, clientPair.PrivateKeyPEM)

	client, err := NewWithPolicies(map[string]DependencyPolicy{
		"catalog": {
			BaseURL: server.URL, AllowedCIDRs: []string{"127.0.0.0/8"},
			TLS: &TLSConfig{CAFile: caPath, CertFile: clientCertPath, KeyFile: clientKeyPath, ServerName: "catalog.internal.test"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Do(context.Background(), Request{Dependency: "catalog", Method: http.MethodGet, URL: server.URL + "/secure"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != http.StatusNoContent {
		t.Fatalf("status=%d, want %d", result.Status, http.StatusNoContent)
	}
}

type testCertificatePair struct {
	CertificatePEM []byte
	PrivateKeyPEM  []byte
}

func createTestCertificate(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, now time.Time, commonName string, usages []x509.ExtKeyUsage, ips []net.IP) testCertificatePair {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: commonName},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(30 * time.Minute),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: usages, IPAddresses: ips,
	}
	if commonName == "catalog.internal.test" {
		template.DNSNames = []string{commonName}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return testCertificatePair{
		CertificatePEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		PrivateKeyPEM:  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	}
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMetadataEndpointsCannotBeAllowedByCIDR(t *testing.T) {
	cases := []struct {
		ip   string
		cidr string
	}{
		{"169.254.169.254", "169.254.0.0/16"},
		{"169.254.170.2", "169.254.0.0/16"},
		{"169.254.170.23", "169.254.0.0/16"},
		{"100.100.100.200", "100.64.0.0/10"},
		{"fd00:ec2::254", "fc00::/7"},
	}
	for _, tc := range cases {
		t.Run(tc.ip, func(t *testing.T) {
			ip := net.ParseIP(tc.ip)
			_, network, err := net.ParseCIDR(tc.cidr)
			if err != nil {
				t.Fatal(err)
			}
			if !matchesAllowedCIDR(ip, []*net.IPNet{network}) {
				t.Fatalf("test CIDR %s should contain %s", tc.cidr, tc.ip)
			}
			if !isMetadataDestinationIP(ip) {
				t.Fatalf("metadata IP %s was not identified", tc.ip)
			}
			if isDestinationAllowed(ip, []*net.IPNet{network}) {
				t.Fatalf("metadata IP %s must remain blocked even with %s", tc.ip, tc.cidr)
			}
		})
	}
}

func TestDNSRebindingContractRejectsMixedPublicAndPrivateAnswers(t *testing.T) {
	public := net.ParseIP("1.1.1.1")
	private := net.ParseIP("10.20.1.25")
	if err := validateResolvedIPs([]net.IP{public, private}, nil); err == nil || !strings.Contains(err.Error(), "blocked by network policy") {
		t.Fatalf("mixed DNS answer set must be rejected, got %v", err)
	}
	if err := validateResolvedIPs([]net.IP{private, public}, nil); err == nil {
		t.Fatal("reversing DNS answer order must not bypass destination policy")
	}
	_, allowed, err := net.ParseCIDR("10.20.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateResolvedIPs([]net.IP{private}, []*net.IPNet{allowed}); err != nil {
		t.Fatalf("explicitly allowed service CIDR rejected: %v", err)
	}
}

func TestRedirectContractRejectsHTTPSDowngrade(t *testing.T) {
	client := newHTTPClient(&http.Transport{})
	previous := &http.Request{URL: &url.URL{Scheme: "https", Host: "service.example"}}
	next := &http.Request{URL: &url.URL{Scheme: "http", Host: "service.example"}}
	if err := client.CheckRedirect(next, []*http.Request{previous}); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("HTTPS-to-HTTP redirect should not be followed, got %v", err)
	}
}
