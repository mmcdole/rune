package session

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mmcdole/rune/lua"
)

const (
	httpDefaultTimeout = 30 * time.Second
	// Responses larger than this fail the request rather than being
	// silently truncated. Scripts consume bodies as Lua strings; a
	// multi-megabyte page is almost certainly a mistake.
	httpMaxBodyBytes = 5 << 20
)

type httpFinished struct {
	callbackID int
	response   *lua.HTTPResponse
	errorText  string
}

func (httpFinished) isInternalEvent() {}

// httpRequest runs req in a worker. Only requests with a callback post a
// result for Session to deliver to Lua under the watchdog.
// Session shutdown cancels both the request and any wait to publish its result,
// then waits for the worker to exit.
func (s *Session) httpRequest(req lua.HTTPRequest) {
	backgroundCtx := s.backgroundCtx
	s.backgroundWork.Go(func() {
		resp, err := doHTTPRequest(backgroundCtx, req)
		if req.CallbackID == 0 {
			return
		}
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		s.postInternalEvent(backgroundCtx, httpFinished{
			callbackID: req.CallbackID,
			response:   resp,
			errorText:  errMsg,
		})
	})
}

func doHTTPRequest(ctx context.Context, req lua.HTTPRequest) (*lua.HTTPResponse, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = httpDefaultTimeout
	}

	var body io.Reader
	if req.Body != "" {
		body = strings.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, req.Method, req.URL, body)
	if err != nil {
		return nil, err
	}
	if httpReq.URL.Scheme != "http" && httpReq.URL.Scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme %q (http or https only)", httpReq.URL.Scheme)
	}
	for k, v := range req.Headers {
		httpReq.Header.Set(k, v)
	}

	client := &http.Client{Timeout: timeout}
	httpResp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer httpResp.Body.Close()

	limited := io.LimitReader(httpResp.Body, httpMaxBodyBytes+1)
	if req.CallbackID == 0 {
		// Drain small responses for connection reuse without buffering them.
		_, err := io.Copy(io.Discard, limited)
		return nil, err
	}
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(data) > httpMaxBodyBytes {
		return nil, fmt.Errorf("response body exceeds the %d MB cap", httpMaxBodyBytes>>20)
	}

	headers := make(map[string]string, len(httpResp.Header))
	for k := range httpResp.Header {
		headers[k] = httpResp.Header.Get(k)
	}
	return &lua.HTTPResponse{
		Status:  httpResp.StatusCode,
		Body:    string(data),
		Headers: headers,
	}, nil
}
