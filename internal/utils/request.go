package utils

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type HTTPCaller struct {
	Client *http.Client
}

var (
	defaultTransport  = NewTransport()
	StreamClient      = NewHTTPClient(0)
	APIClient         = NewHTTPClient(30 * time.Second)
	SegmentClient     = NewHTTPClient(30 * time.Second)
	ThumbnailClient   = NewHTTPClient(10 * time.Second)
	DefaultHTTPCaller = &HTTPCaller{Client: StreamClient}
	APIHTTPCaller     = &HTTPCaller{Client: APIClient}
)

func NewTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	transport.ForceAttemptHTTP2 = true
	transport.TLSHandshakeTimeout = 10 * time.Second
	transport.ResponseHeaderTimeout = 20 * time.Second
	transport.IdleConnTimeout = 90 * time.Second
	transport.ExpectContinueTimeout = time.Second
	transport.MaxIdleConns = 128
	transport.MaxIdleConnsPerHost = 32
	transport.MaxConnsPerHost = 64
	return transport
}

func NewHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: defaultTransport,
		Timeout:   timeout,
	}
}

func (a HTTPCaller) Call(rawURL string, params RequestParams) (*http.Response, error) {
	return a.CallContext(context.Background(), rawURL, params)
}

func (a HTTPCaller) CallContext(ctx context.Context, rawURL string, params RequestParams) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var body io.Reader
	switch params.Method {
	case http.MethodGet, http.MethodOptions, http.MethodHead:
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		body = strings.NewReader(strings.Join(params.BodyString, "&"))
	default:
		return nil, fmt.Errorf("unsupported method: %s", params.Method)
	}

	req, err := http.NewRequestWithContext(ctx, params.Method, rawURL, body)
	if err != nil {
		return nil, err
	}

	for key, value := range params.Headers {
		req.Header.Set(key, value)
	}

	for key, value := range params.Cookies {
		req.AddCookie(&http.Cookie{Name: key, Value: value})
	}

	switch params.Method {
	case http.MethodGet, http.MethodOptions, http.MethodHead:
		if len(params.Query) > 0 {
			q := req.URL.Query()
			for key, value := range params.Query {
				q.Add(key, value)
			}
			req.URL.RawQuery = q.Encode()
		}
	}

	client := a.Client
	if client == nil {
		client = DefaultHTTPCaller.Client
	}

	var resp *http.Response
	if params.Redirects > 0 {
		cloned := *client
		cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= params.Redirects {
				return http.ErrUseLastResponse
			}
			return nil
		}
		resp, err = cloned.Do(req)
	} else {
		resp, err = client.Do(req)
	}

	if err != nil {
		return nil, fmt.Errorf("request error: %w", err)
	}

	return resp, nil
}

type RequestParams struct {
	Method     string
	Redirects  int
	Headers    map[string]string
	Query      map[string]string
	BodyString []string
	Cookies    map[string]string
}

func Request(rawURL string, params RequestParams) (*http.Response, error) {
	return APIHTTPCaller.Call(rawURL, params)
}

func RequestContext(ctx context.Context, rawURL string, params RequestParams) (*http.Response, error) {
	return APIHTTPCaller.CallContext(ctx, rawURL, params)
}

type RetryCaller struct {
	Caller       *HTTPCaller
	MaxAttempts  int
	ExponentBase float64
	StartDelay   time.Duration
	MaxDelay     time.Duration
}

var ErrMaxRetryAttempts = errors.New("max retry attempts reached")

const maxRetryAfterWait = 60 * time.Second

func IsRetryableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}

	var (
		certUnknownAuth x509.UnknownAuthorityError
		certInvalid     x509.CertificateInvalidError
		certHostname    x509.HostnameError
		tlsHeaderErr    tls.RecordHeaderError
		urlErr          *url.Error
	)
	if errors.As(err, &certUnknownAuth) ||
		errors.As(err, &certInvalid) ||
		errors.As(err, &certHostname) ||
		errors.As(err, &tlsHeaderErr) {
		return false
	}
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		msg := strings.ToLower(urlErr.Err.Error())
		if strings.Contains(msg, "unsupported protocol scheme") ||
			strings.Contains(msg, "invalid url") ||
			strings.Contains(msg, "missing protocol scheme") ||
			strings.Contains(msg, "missing port in address") ||
			strings.Contains(msg, "no host in request url") {
			return false
		}
	}

	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "eof") ||
		strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "temporary")
}

func IsRetryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func ParseRetryAfter(header string) time.Duration {
	value := strings.TrimSpace(header)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		wait := time.Until(when)
		if wait <= 0 {
			return 0
		}
		return wait
	}
	return 0
}

func isIdempotentMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func (r *RetryCaller) Request(rawURL string, params RequestParams) (*http.Response, error) {
	return r.RequestContext(context.Background(), rawURL, params)
}

func (r *RetryCaller) RequestContext(ctx context.Context, rawURL string, params RequestParams) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	caller := r.Caller
	if caller == nil {
		caller = DefaultHTTPCaller
	}
	maxAttempts := r.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	idempotent := isIdempotentMethod(params.Method)
	retryAfterCap := max(r.MaxDelay, maxRetryAfterWait)

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}

		resp, err := caller.CallContext(ctx, rawURL, params)
		if err == nil {
			if !idempotent || !IsRetryableStatus(resp.StatusCode) || attempt >= maxAttempts-1 {
				return resp, nil
			}
			wait := applyJitter(computeBackoffDelay(r.StartDelay, r.MaxDelay, r.ExponentBase, attempt), r.MaxDelay)
			if retryAfter := ParseRetryAfter(resp.Header.Get("Retry-After")); retryAfter > wait {
				wait = min(retryAfter, retryAfterCap)
			}
			if resp.Body != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
				_ = resp.Body.Close()
			}
			if waitErr := sleepWithContext(ctx, wait); waitErr != nil {
				return nil, waitErr
			}
			continue
		}

		lastErr = err
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		attemptTimedOut := errors.Is(err, context.DeadlineExceeded)
		if !idempotent || (!attemptTimedOut && !IsRetryableError(err)) {
			return nil, err
		}
		if attempt >= maxAttempts-1 {
			break
		}

		wait := applyJitter(computeBackoffDelay(r.StartDelay, r.MaxDelay, r.ExponentBase, attempt), r.MaxDelay)
		if waitErr := sleepWithContext(ctx, wait); waitErr != nil {
			return nil, waitErr
		}
	}

	return nil, errors.Join(lastErr, ErrMaxRetryAttempts)
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		if !timer.Stop() {
			<-timer.C
		}
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
