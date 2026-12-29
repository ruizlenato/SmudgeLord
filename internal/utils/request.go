package utils

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

type HTTPCaller struct {
	Client *http.Client
}

var (
	defaultTransport  = NewTransport()
	DefaultHTTPCaller = &HTTPCaller{Client: NewHTTPClient(0)}
	APIHTTPCaller     = &HTTPCaller{Client: NewHTTPClient(30 * time.Second)}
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
	return DefaultHTTPCaller.Call(rawURL, params)
}

func RequestContext(ctx context.Context, rawURL string, params RequestParams) (*http.Response, error) {
	return DefaultHTTPCaller.CallContext(ctx, rawURL, params)
}

type RetryCaller struct {
	Caller       *HTTPCaller
	MaxAttempts  int
	ExponentBase float64
	StartDelay   time.Duration
	MaxDelay     time.Duration
}

var ErrMaxRetryAttempts = errors.New("max retry attempts reached")

func (r *RetryCaller) Request(rawURL string, params RequestParams) (*http.Response, error) {
	return r.RequestContext(context.Background(), rawURL, params)
}

func (r *RetryCaller) RequestContext(ctx context.Context, rawURL string, params RequestParams) (*http.Response, error) {
	caller := r.Caller
	if caller == nil {
		caller = DefaultHTTPCaller
	}

	resp, err := RetryWithBackoffContext(
		ctx,
		func(callCtx context.Context) (*http.Response, error) {
			return caller.CallContext(callCtx, rawURL, params)
		},
		r.MaxAttempts,
		r.StartDelay,
		r.MaxDelay,
		r.ExponentBase,
	)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || (ctx != nil && ctx.Err() != nil) {
			return nil, err
		}
		return nil, errors.Join(err, ErrMaxRetryAttempts)
	}
	return resp, nil
}
