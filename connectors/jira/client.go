package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/pkg/connector"
)

const (
	// API-token based methods. Atlassian does not allow third-party products to
	// collect these tokens; they remain for internal testing and the customer's
	// own integrations only.
	APIToken       = "api_token"
	ScopedToken    = "scoped_token"
	ServiceAccount = "service_account"
	// Service account OAuth 2.0 client credentials (2LO).
	OAuthClientCredentials = "oauth_client_credentials"
	// OAuth 2.0 authorization code with PKCE through a Jira Data Center
	// incoming application link. The site is the Data Center base URL.
	OAuthAuthorizationCode = "oauth_authorization_code"
)

const tokenURL = "https://auth.atlassian.com/oauth/token"

type Config struct {
	AuthType string `json:"authType"`
	Site     string `json:"site"`
	CloudID  string `json:"cloudId"`
	Email    string `json:"email"`
	ClientID string `json:"clientId"`
}

var clientIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{8,128}$`)

var siteName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.atlassian\.net$`)
var cloudID = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)

// DataCenter reports whether the connection targets a Jira Data Center site.
func (c Config) DataCenter() bool { return c.AuthType == OAuthAuthorizationCode && c.ClientID != "" }

// CloudGrant identifies a connection authorized through BrightFlow's Jira Cloud app.
func (c Config) CloudGrant() bool { return c.AuthType == OAuthAuthorizationCode && c.ClientID == "" }

// CloudSite validates the Jira Cloud site selected for authorization.
func CloudSite(site string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(site))
	if err != nil || u.Scheme != "https" || !siteName.MatchString(u.Host) || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return "", ErrInput("invalid_jira_site")
	}
	return "https://" + u.Host, nil
}

// OAuth reports whether requests carry an OAuth access token that can be renewed.
func (c Config) OAuth() bool {
	return c.AuthType == OAuthClientCredentials || c.AuthType == OAuthAuthorizationCode
}

var contextPath = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+){0,4}$`)

// DataCenterSite validates and normalizes a Jira Data Center base URL. Only
// public HTTPS sites on port 443 can be reached.
func DataCenterSite(site string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(site))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || (u.Port() != "" && u.Port() != "443") || len(site) > 200 {
		return "", ErrInput("invalid_jira_site")
	}
	if strings.HasSuffix(strings.ToLower(u.Hostname()), ".atlassian.net") {
		return "", ErrInput("use_jira_cloud")
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	if !contextPath.MatchString(path) {
		return "", ErrInput("invalid_jira_site")
	}
	return "https://" + strings.ToLower(u.Hostname()) + path, nil
}

// OAuthURL is the Data Center OAuth 2.0 provider base (authorize and token endpoints).
func (c Config) OAuthURL() string { return c.Site + "/rest/oauth2/latest" }

func (c Config) BaseURL() (string, error) {
	switch c.AuthType {
	case OAuthAuthorizationCode:
		if c.CloudGrant() {
			if _, err := CloudSite(c.Site); err != nil {
				return "", err
			}
			if !cloudID.MatchString(c.CloudID) {
				return "", ErrInput("invalid_jira_cloud_id")
			}
			return "https://api.atlassian.com/ex/jira/" + strings.ToLower(c.CloudID) + "/rest/api/3", nil
		}
		site, err := DataCenterSite(c.Site)
		if err != nil || site != c.Site {
			return "", ErrInput("invalid_jira_site")
		}
		if c.CloudID != "" || c.Email != "" {
			return "", ErrInput("invalid_jira_site")
		}
		if !clientIDPattern.MatchString(c.ClientID) {
			return "", ErrInput("invalid_oauth_client_id")
		}
		return c.Site + "/rest/api/2", nil
	case APIToken:
		if c.ClientID != "" {
			return "", ErrInput("invalid_oauth_client_id")
		}
		u, err := url.Parse(c.Site)
		if err != nil || u.Scheme != "https" || !siteName.MatchString(u.Host) || u.User != nil ||
			u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") || c.CloudID != "" {
			return "", ErrInput("invalid_jira_site")
		}
		if !validEmail(c.Email) {
			return "", ErrInput("invalid_jira_email")
		}
		return "https://" + u.Host + "/rest/api/3", nil
	case ScopedToken, ServiceAccount, OAuthClientCredentials:
		if !cloudID.MatchString(c.CloudID) || c.Site != "" {
			return "", ErrInput("invalid_jira_cloud_id")
		}
		if (c.AuthType == ScopedToken && !validEmail(c.Email)) || (c.AuthType != ScopedToken && c.Email != "") {
			return "", ErrInput("invalid_jira_email")
		}
		if (c.AuthType == OAuthClientCredentials) != (c.ClientID != "") ||
			(c.ClientID != "" && !clientIDPattern.MatchString(c.ClientID)) {
			return "", ErrInput("invalid_oauth_client_id")
		}
		return "https://api.atlassian.com/ex/jira/" + strings.ToLower(c.CloudID) + "/rest/api/3", nil
	default:
		return "", ErrInput("invalid_jira_auth_type")
	}
}

func validEmail(email string) bool {
	addr, err := mail.ParseAddress(email)
	return err == nil && len(email) <= 254 && addr.Address == email && !strings.Contains(email, ":")
}

type ErrInput string

func (e ErrInput) Error() string { return string(e) }

type UpstreamError struct {
	Status          int
	RetryAfterValue string
	// Reason is the RateLimit-Reason of a 429, when it is a documented value.
	Reason string
	// ResetValue is the X-RateLimit-Reset of a 429 (RFC 3339), used when Retry-After is absent.
	ResetValue string
	Uncertain  bool
	// OAuth is set when the token endpoint rejected the client credentials.
	OAuth bool
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("Jira request failed (status %d)", e.Status)
}

// Class implements connector.ClassifiedError.
func (e *UpstreamError) Class() connector.ErrorClass {
	switch {
	case e.Status == 0:
		return connector.ErrUnreachable
	case e.Status == 401 || (e.OAuth && e.Status >= 400 && e.Status < 500 && e.Status != 429):
		return connector.ErrAuthentication
	case e.Status == 403:
		return connector.ErrPermission
	case e.Status == 429:
		return connector.ErrRateLimited
	case e.Status >= 400 && e.Status < 500:
		return connector.ErrInvalidRequest
	default:
		return connector.ErrRemote
	}
}

// RetryAfter returns the minimum wait Jira requested, or zero. Retry-After
// comes first; a 429 without it falls back to X-RateLimit-Reset.
func (e *UpstreamError) RetryAfter() time.Duration {
	if seconds, err := strconv.ParseUint(e.RetryAfterValue, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if date, err := http.ParseTime(e.RetryAfterValue); err == nil {
		return max(time.Until(date), 0)
	}
	if reset, err := time.Parse(time.RFC3339, e.ResetValue); err == nil {
		return max(time.Until(reset), 0)
	}
	return 0
}

// Documented RateLimit-Reason values
// (https://developer.atlassian.com/cloud/jira/platform/rate-limiting/).
const (
	ReasonQuotaGlobal = "jira-quota-global-based"
	ReasonQuotaTenant = "jira-quota-tenant-based"
	ReasonBurst       = "jira-burst-based"
	ReasonPerIssue    = "jira-per-issue-on-write"
)

// RateLimitReason implements connector.RateLimitError.
func (e *UpstreamError) RateLimitReason() string { return e.Reason }

// PausesConnection implements connector.RateLimitError. Atlassian asks to
// pause all requests on a quota limit; a burst limit affects one endpoint and
// a per-issue limit one issue. An unknown or missing reason is treated as a quota.
func (e *UpstreamError) PausesConnection() bool {
	return e.Reason != ReasonBurst && e.Reason != ReasonPerIssue
}

func rateLimitReason(value string) string {
	switch value {
	case ReasonQuotaGlobal, ReasonQuotaTenant, ReasonBurst, ReasonPerIssue:
		return value
	}
	return ""
}

func rateLimitReset(value string) string {
	if reset, err := time.Parse(time.RFC3339, value); err == nil {
		return reset.UTC().Format(time.RFC3339)
	}
	return ""
}

type Client struct{ http *http.Client }

// HTTP returns the client's HTTP client, which only reaches public HTTPS
// destinations (or the configured proxy). Other connectors share it.
func (c *Client) HTTP() *http.Client { return c.http }

func NewClient(transport http.RoundTripper) *Client {
	if transport == nil {
		return NewNetworkClient(NetworkOptions{})
	}
	return &Client{http: &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

var special = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
}

func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, errors.New("Jira HTTPS destination required")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 4 * time.Second}
	for _, ip := range ips {
		if !public(ip) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("no reachable public Jira address")
}

func public(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || (addr.Is6() && !netip.MustParsePrefix("2000::/3").Contains(addr)) {
		return false
	}
	for _, block := range special {
		if block.Contains(addr) {
			return false
		}
	}
	return true
}

// StaticAuth authorizes requests with a stored API token (internal use only).
type StaticAuth struct {
	Config Config
	Token  string
}

func (a StaticAuth) Authorize(_ context.Context, req *http.Request) error {
	if a.Config.AuthType == ServiceAccount {
		req.Header.Set("Authorization", "Bearer "+a.Token)
	} else {
		req.SetBasicAuth(a.Config.Email, a.Token)
	}
	return nil
}

func (StaticAuth) Invalidate(context.Context) error { return nil }

const maxResponse = 4 << 20

func (c *Client) call(ctx context.Context, config Config, auth connector.AuthProvider, method, path string, body any, write bool) (json.RawMessage, error) {
	base, err := config.BaseURL()
	if err != nil {
		return nil, err
	}
	var data []byte
	if body != nil {
		if data, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	for attempt := 0; ; attempt++ {
		result, err := c.send(ctx, auth, method, base+path, data, body != nil, write)
		var upstream *UpstreamError
		// A rejected bearer token is discarded once; reads are retried with a new token.
		// Writes are never repeated automatically.
		if errors.As(err, &upstream) && upstream.Status == 401 && config.OAuth() && attempt == 0 {
			if invalidateErr := auth.Invalidate(ctx); invalidateErr != nil {
				return nil, invalidateErr
			}
			if !write {
				continue
			}
		}
		return result, err
	}
}

func (c *Client) send(ctx context.Context, auth connector.AuthProvider, method, target string, data []byte, hasBody, write bool) (json.RawMessage, error) {
	var payload io.Reader
	if hasBody {
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := auth.Authorize(ctx, req); err != nil {
		return nil, err
	}
	if write {
		req.GetBody = nil
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &UpstreamError{Uncertain: write}
	}
	defer resp.Body.Close()
	if strings.EqualFold(resp.Header.Get("X-RateLimit-NearLimit"), "true") {
		connector.ReportNearLimit(ctx)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponse))
		failure := &UpstreamError{Status: resp.StatusCode, RetryAfterValue: retryAfter(resp.Header.Get("Retry-After")), Uncertain: write && resp.StatusCode >= 500}
		if resp.StatusCode == 429 {
			failure.Reason = rateLimitReason(resp.Header.Get("RateLimit-Reason"))
			failure.ResetValue = rateLimitReset(resp.Header.Get("X-RateLimit-Reset"))
		}
		return nil, failure
	}
	if resp.StatusCode == 204 {
		return json.RawMessage("{}"), nil
	}
	result, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(result) > maxResponse || !json.Valid(result) {
		return nil, &UpstreamError{Uncertain: write}
	}
	return result, nil
}

// Token is an access token issued for service account client credentials.
type Token struct {
	AccessToken string
	Scope       string
	ExpiresAt   time.Time
}

// RequestToken exchanges service account client credentials for an access token.
// The lifetime comes from the response's expires_in; it is never assumed.
func (c *Client) RequestToken(ctx context.Context, clientID, secret string) (Token, error) {
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_secret": {secret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	issued := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return Token{}, &UpstreamError{OAuth: true}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return Token{}, &UpstreamError{OAuth: true}
	}
	if resp.StatusCode != http.StatusOK {
		return Token{}, &UpstreamError{Status: resp.StatusCode, OAuth: true, RetryAfterValue: retryAfter(resp.Header.Get("Retry-After"))}
	}
	var body struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
		Scope       string `json:"scope"`
	}
	if json.Unmarshal(data, &body) != nil || body.AccessToken == "" || len(body.AccessToken) > 16<<10 ||
		!strings.EqualFold(body.TokenType, "bearer") || body.ExpiresIn <= 0 || body.ExpiresIn > 7*24*3600 {
		return Token{}, &UpstreamError{Status: resp.StatusCode, OAuth: true}
	}
	return Token{AccessToken: body.AccessToken, Scope: body.Scope, ExpiresAt: issued.Add(time.Duration(body.ExpiresIn) * time.Second)}, nil
}

func retryAfter(value string) string {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return strconv.FormatUint(seconds, 10)
	}
	if date, err := http.ParseTime(value); err == nil {
		return date.UTC().Format(http.TimeFormat)
	}
	return ""
}
