package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/motherduckdb/terraform-provider-motherduck/internal/retry"
)

const DefaultBaseURL = "https://api.motherduck.com"

const (
	maxErrorBodyBytes   = 1 << 20
	maxSuccessBodyBytes = 16 << 20
	maxRetryAfterDelay  = 30 * time.Second
)

type Client struct {
	baseURL    string
	token      string
	userAgent  string
	httpClient *http.Client
	users      *userListCache
}

// userListCache holds recent GET /v1/users listings. A refresh reads one
// listing per managed service account, so without it an organization with
// many service accounts walks the whole user list once per account.
type userListCache struct {
	mu       sync.Mutex
	entries  map[string]userListEntry
	inflight map[string]chan struct{}
}

type userListEntry struct {
	users   []User
	fetched time.Time
}

// options collects Option values before the client is built, so the result
// does not depend on the order options are passed in.
type options struct {
	httpClient *http.Client
	timeout    time.Duration
	userAgent  string
}

type Option func(*options)

// WithHTTPClient uses a copy of httpClient for requests. The caller's client
// is never modified.
func WithHTTPClient(httpClient *http.Client) Option {
	return func(o *options) {
		if httpClient != nil {
			o.httpClient = httpClient
		}
	}
}

// WithTimeout sets the per-request timeout. It applies whether it is passed
// before or after WithHTTPClient.
func WithTimeout(timeout time.Duration) Option {
	return func(o *options) {
		if timeout > 0 {
			o.timeout = timeout
		}
	}
}

func WithUserAgent(userAgent string) Option {
	return func(o *options) {
		o.userAgent = strings.TrimSpace(userAgent)
	}
}

func New(baseURL, token string, opts ...Option) (*Client, error) {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultBaseURL
	}
	if err := ValidateBaseURL(baseURL); err != nil {
		return nil, fmt.Errorf("base URL %s", err)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	httpClient := &http.Client{Timeout: 30 * time.Second}
	if o.httpClient != nil {
		copied := *o.httpClient
		httpClient = &copied
	}
	if o.timeout > 0 {
		httpClient.Timeout = o.timeout
	}
	httpClient.CheckRedirect = checkRedirect(httpClient.CheckRedirect)
	return &Client{
		baseURL: strings.TrimRight(parsed.String(), "/"),
		// Trim once here: a token sourced from a file often carries a trailing
		// newline, which would otherwise surface as an opaque
		// "invalid header field value" error on every request.
		token:      strings.TrimSpace(token),
		userAgent:  o.userAgent,
		httpClient: httpClient,
		users:      &userListCache{entries: map[string]userListEntry{}, inflight: map[string]chan struct{}{}},
	}, nil
}

// maxRedirects matches the limit net/http applies when CheckRedirect is nil.
const maxRedirects = 10

// errRedirectRefused marks a redirect that checkRedirect refused. Retrying
// would only meet the same redirect, so the request fails at once.
var errRedirectRefused = errors.New("refusing MotherDuck API redirect")

// checkRedirect refuses a redirect that would send the admin token over
// cleartext HTTP or to another host. net/http keeps the Authorization header
// when a redirect changes only the scheme or the port, and also when it moves
// to a subdomain. Only a plain HTTP request to a loopback host, as local tests
// use, may follow a redirect over plain HTTP. A redirect policy on a client
// passed with WithHTTPClient still applies after these checks.
func checkRedirect(next func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) == 0 {
			return nil
		}
		original, target := via[0].URL, req.URL
		if !strings.EqualFold(target.Scheme, "https") && (strings.EqualFold(original.Scheme, "https") || !isLoopbackHost(target.Hostname())) {
			return fmt.Errorf("%w from %s to %s, because the admin token is sent only over HTTPS", errRedirectRefused, redirectEndpoint(original), redirectEndpoint(target))
		}
		if !strings.EqualFold(target.Host, original.Host) {
			return fmt.Errorf("%w from %s to %s, because the admin token is sent only to the configured API host", errRedirectRefused, redirectEndpoint(original), redirectEndpoint(target))
		}
		if next != nil {
			return next(req, via)
		}
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		return nil
	}
}

// redirectEndpoint names a redirect endpoint by scheme and host only. The path
// and query can carry identifiers that do not belong in an error message.
func redirectEndpoint(u *url.URL) string {
	return u.Scheme + "://" + u.Host
}

func (c *Client) Available() bool {
	return c != nil && c.token != ""
}

func (c *Client) CreateServiceAccount(ctx context.Context, req CreateServiceAccountRequest) (*ServiceAccount, error) {
	var out ServiceAccount
	err := c.do(ctx, http.MethodPost, "/v1/users", req, &out)
	c.forgetUsers()
	return &out, err
}

func (c *Client) DeleteUser(ctx context.Context, username string) error {
	err := c.do(ctx, http.MethodDelete, "/v1/users/"+url.PathEscape(username), nil, nil)
	c.forgetUsers()
	return err
}

// forgetUsers drops the cached listings after a write that changes them.
func (c *Client) forgetUsers() {
	if c == nil || c.users == nil {
		return
	}
	c.users.mu.Lock()
	c.users.entries = map[string]userListEntry{}
	for key, done := range c.users.inflight {
		delete(c.users.inflight, key)
		close(done)
	}
	c.users.mu.Unlock()
}

// ListUsersRecent returns a listing fetched at most maxAge ago, or fetches a
// new one. cached reports whether the result came from an earlier fetch.
// Concurrent callers wait for one fetch and share its result. Use it only
// where a slightly old listing is acceptable and a miss is confirmed with
// ListUsers, never to decide a delete.
func (c *Client) ListUsersRecent(ctx context.Context, filter ListUsersFilter, maxAge time.Duration) (users []User, cached bool, err error) {
	if c == nil || c.users == nil {
		users, err = c.ListUsers(ctx, filter)
		return users, false, err
	}
	key := filter.cacheKey()
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		c.users.mu.Lock()
		if entry, ok := c.users.entries[key]; ok && time.Since(entry.fetched) <= maxAge {
			c.users.mu.Unlock()
			return entry.users, true, nil
		}
		if call, ok := c.users.inflight[key]; ok {
			c.users.mu.Unlock()
			select {
			case <-call:
				continue
			case <-ctx.Done():
				return nil, false, ctx.Err()
			}
		}
		call := make(chan struct{})
		c.users.inflight[key] = call
		c.users.mu.Unlock()

		users, err = c.ListUsers(ctx, filter)
		c.users.mu.Lock()
		current, active := c.users.inflight[key]
		if active && current == call {
			delete(c.users.inflight, key)
			if err == nil {
				c.users.entries[key] = userListEntry{users: users, fetched: time.Now()}
			}
			close(call)
		}
		c.users.mu.Unlock()
		if !active || current != call {
			continue
		}
		return users, false, err
	}
}

func (f ListUsersFilter) cacheKey() string {
	part := func(value *bool) string {
		if value == nil {
			return "any"
		}
		return strconv.FormatBool(*value)
	}
	return part(f.IsServiceAccount) + "/" + part(f.IsDeprovisioned)
}

func (c *Client) CreateToken(ctx context.Context, username string, req CreateTokenRequest) (*Token, error) {
	var out Token
	err := c.do(ctx, http.MethodPost, "/v1/users/"+url.PathEscape(username)+"/tokens", req, &out)
	return &out, err
}

func (c *Client) ListTokens(ctx context.Context, username string) ([]Token, error) {
	basePath := "/v1/users/" + url.PathEscape(username) + "/tokens"
	return collectPages(basePath, func(path string) ([]Token, string, error) {
		var out ListTokensResponse
		if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
			return nil, "", err
		}
		// Refresh treats absence from the complete inventory as deletion.
		// Only an explicit array of identifiable rows can establish absence.
		if out.Tokens == nil {
			return nil, "", errors.New("decoding MotherDuck API response: expected a tokens array")
		}
		for _, token := range out.Tokens {
			if token.ID == "" || strings.TrimSpace(token.ID) != token.ID {
				return nil, "", errors.New("decoding MotherDuck API response: missing or malformed token ID")
			}
		}
		return out.Tokens, out.nextCursor(), nil
	})
}

func (c *Client) DeleteToken(ctx context.Context, username, tokenID string) error {
	path := "/v1/users/" + url.PathEscape(username) + "/tokens/" + url.PathEscape(tokenID)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

func (c *Client) GetDucklingConfig(ctx context.Context, username string) (*DucklingConfig, error) {
	var out DucklingConfig
	err := c.do(ctx, http.MethodGet, "/v1/users/"+url.PathEscape(username)+"/instances", nil, &out)
	return &out, err
}

func (c *Client) SetDucklingConfig(ctx context.Context, username string, cfg DucklingConfig) (*DucklingConfig, error) {
	var out DucklingConfig
	err := c.do(ctx, http.MethodPut, "/v1/users/"+url.PathEscape(username)+"/instances", map[string]any{"config": cfg}, &out)
	return &out, err
}

func (c *Client) ActiveAccounts(ctx context.Context) (*ActiveAccountsResponse, error) {
	basePath := "/v1/active_accounts"
	accounts, err := collectPages(basePath, func(path string) ([]ActiveAccount, string, error) {
		var out ActiveAccountsResponse
		if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
			return nil, "", err
		}
		return out.Accounts, out.nextCursor(), nil
	})
	if err != nil {
		return nil, err
	}
	return &ActiveAccountsResponse{Accounts: accounts}, nil
}

// maxListUsersPageSize is the largest page GET /v1/users accepts. A larger
// limit is a 400.
const maxListUsersPageSize = 1000

// ListUsers walks every page of GET /v1/users and returns each user once.
// MotherDuck pages by offset, so a user inserted mid-walk can repeat across a
// page boundary. Keeping the first copy of each ID stops that duplicate from
// breaking a for_each keyed by username.
func (c *Client) ListUsers(ctx context.Context, filter ListUsersFilter) ([]User, error) {
	query := url.Values{}
	query.Set("limit", strconv.Itoa(maxListUsersPageSize))
	if filter.IsServiceAccount != nil {
		query.Set("is_service_account", strconv.FormatBool(*filter.IsServiceAccount))
	}
	if filter.IsDeprovisioned != nil {
		query.Set("is_deprovisioned", strconv.FormatBool(*filter.IsDeprovisioned))
	}
	users, err := collectPages("/v1/users?"+query.Encode(), func(path string) ([]User, string, error) {
		var out ListUsersResponse
		if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
			return nil, "", err
		}
		// A response without the array is malformed, not an empty organization.
		if out.Users == nil {
			return nil, "", errors.New("decoding MotherDuck API response: expected a users array")
		}
		return out.Users, out.NextPageToken, nil
	})
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(users))
	unique := users[:0]
	for _, user := range users {
		if _, ok := seen[user.ID]; ok {
			continue
		}
		seen[user.ID] = struct{}{}
		unique = append(unique, user)
	}
	return unique, nil
}

// collectPages starts from an empty slice, so a listing with no items encodes
// as an empty JSON array instead of null.
func collectPages[T any](basePath string, fetch func(string) ([]T, string, error)) ([]T, error) {
	result := make([]T, 0)
	var cursor string
	seen := map[string]struct{}{}
	for {
		items, nextCursor, err := fetch(pathWithCursor(basePath, cursor))
		if err != nil {
			return nil, err
		}
		result = append(result, items...)
		if nextCursor == "" {
			return result, nil
		}
		if _, ok := seen[nextCursor]; ok {
			return nil, fmt.Errorf("MotherDuck API pagination loop detected for %s", basePath)
		}
		seen[nextCursor] = struct{}{}
		cursor = nextCursor
	}
}

func (c *Client) CreateDiveEmbedSession(ctx context.Context, diveID string, req EmbedSessionRequest) (*EmbedSessionResponse, error) {
	var out EmbedSessionResponse
	err := c.do(ctx, http.MethodPost, "/v1/dives/"+url.PathEscape(diveID)+"/embed-session", req, &out)
	return &out, err
}

// CreateShortLivedToken mints a short-lived token for the identity behind the
// admin token. It cannot mint a token for another user.
func (c *Client) CreateShortLivedToken(ctx context.Context, req ShortLivedTokenRequest) (*ShortLivedTokenResponse, error) {
	var out ShortLivedTokenResponse
	err := c.do(ctx, http.MethodPost, "/v1/tokens/short-lived", req, &out)
	return &out, err
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) (err error) {
	if !c.Available() {
		return ErrMissingAdminToken
	}
	if err := validateRequestPath(path); err != nil {
		return err
	}

	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	start := time.Now()
	res, err := c.doWithRetry(ctx, req)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := res.Body.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	tflog.Debug(ctx, "MotherDuck REST request completed", map[string]any{
		"method":      method,
		"path":        path,
		"status_code": res.StatusCode,
		"duration_ms": time.Since(start).Milliseconds(),
	})

	success := res.StatusCode >= 200 && res.StatusCode < 300
	maxBodyBytes := maxErrorBodyBytes
	if success {
		maxBodyBytes = maxSuccessBodyBytes
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(maxBodyBytes)+1))
	if err != nil {
		return err
	}
	truncated := len(data) > maxBodyBytes
	if truncated {
		data = data[:maxBodyBytes]
	}
	if !success {
		apiErr := &APIError{StatusCode: res.StatusCode, Body: string(data), BodyTruncated: truncated}
		_ = json.Unmarshal(data, apiErr)
		return apiErr
	}
	if truncated {
		return fmt.Errorf("MotherDuck API response exceeded the %d-byte safety limit", maxSuccessBodyBytes)
	}
	if out == nil {
		return nil
	}
	// Missing objects are not empty inventories. In particular, treating an
	// empty token listing as success would remove live credentials from state.
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("decoding MotherDuck API response: expected a JSON response object, got an empty or null body")
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decoding MotherDuck API response: %w", err)
	}
	return nil
}

const maxAttempts = 4

func (c *Client) doWithRetry(ctx context.Context, req *http.Request) (*http.Response, error) {
	idempotent := retryableMethod(req.Method)
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		final := attempt == maxAttempts-1
		retryReq := req.Clone(ctx)
		if req.GetBody != nil {
			var err error
			retryReq.Body, err = req.GetBody()
			if err != nil {
				return nil, err
			}
		}
		res, err := c.httpClient.Do(retryReq)
		if err != nil {
			// A transport error can arrive after the server processed the
			// request, so only idempotent methods are retried.
			lastErr = err
			if !idempotent || final || errors.Is(err, errRedirectRefused) {
				return nil, err
			}
			if sleepErr := retry.Sleep(ctx, jitter(retryDelay(attempt+1))); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}
		if final || !retryableStatus(req.Method, res.StatusCode) {
			return res, nil
		}
		delay := jitter(retryDelay(attempt + 1))
		if retryAfter := retryAfterDelay(res.Header.Get("Retry-After")); retryAfter > 0 {
			delay = retryAfter
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxErrorBodyBytes))
		_ = res.Body.Close()
		if err := retry.Sleep(ctx, delay); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func retryableMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodDelete, http.MethodPut:
		return true
	default:
		return false
	}
}

// retryableStatus reports whether a response status should be retried for a
// method. POST is never retried because MotherDuck does not document that a
// 429 or gateway error means the create was not processed, and a replayed
// create could mint a duplicate token or service account.
func retryableStatus(method string, statusCode int) bool {
	switch statusCode {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return retryableMethod(method)
	default:
		return false
	}
}

func retryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	return time.Duration(250*(1<<(attempt-1))) * time.Millisecond
}

// jitter spreads retries across the upper half of the backoff window so
// concurrent Terraform operations do not retry in lockstep.
func jitter(delay time.Duration) time.Duration {
	if delay <= 1 {
		return delay
	}
	half := delay / 2
	return half + rand.N(delay-half+1) // #nosec G404 -- retry jitter needs no cryptographic randomness.
}

func retryAfterDelay(value string) time.Duration {
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds > 0 {
		if seconds >= int64(maxRetryAfterDelay/time.Second) {
			return maxRetryAfterDelay
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		if delay := time.Until(when); delay > 0 {
			return min(delay, maxRetryAfterDelay)
		}
	}
	return 0
}

func pathWithCursor(path, cursor string) string {
	if cursor == "" {
		return path
	}
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	return path + separator + "page_token=" + url.QueryEscape(cursor)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
