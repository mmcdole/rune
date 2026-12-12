package lua

import "github.com/mmcdole/rune/script"

// OnHTTPResult delivers a completed HTTP request into Lua
// (rune.http._deliver). Exactly one of resp/errMsg is set. Called on
// the session goroutine, like every other Go -> Lua entry.
func (e *Engine) OnHTTPResult(id int, resp *HTTPResponse, errMsg string) {
	var respArg any
	var errArg any
	if errMsg != "" {
		errArg = errMsg
	} else if resp != nil {
		headers := make(map[string]any, len(resp.Headers))
		for k, v := range resp.Headers {
			headers[k] = v
		}
		respArg = script.Tree{V: map[string]any{
			"status":  float64(resp.Status),
			"body":    resp.Body,
			"headers": headers,
		}}
	}

	e.dispatch("http callback", "rune.http", "_deliver", id, respArg, errArg)
}

// registerHTTPFuncs registers rune._http.* primitives.
//
// Go assigns callback ids and performs requests off the session goroutine,
// delivering the outcome through Engine.OnHTTPResult; the Lua http module
// (http.lua) owns the id -> callback mapping and all argument policy, so
// callback state lives in exactly one place and dies with the VM on reload.
func (e *Engine) registerHTTPFuncs() {
	e.vm.RegisterModule("rune._http", map[string]script.GoFunc{
		// rune._http.request({method, url, body?, headers?, timeout?, has_callback})
		"request": func(c *script.Call) error {
			opts := c.Table(1)

			req := HTTPRequest{
				Method: opts.Field("method").Str(),
				URL:    opts.Field("url").Str(),
				Body:   opts.Field("body").Str(),
			}
			if req.Method == "" || req.URL == "" {
				return c.Errorf("rune._http.request: method and url are required")
			}
			if timeout := opts.Field("timeout"); timeout.Kind() == script.KindNumber {
				req.Timeout = toDuration(timeout.Num())
			}
			if headers := opts.Field("headers").Table(); headers != nil {
				req.Headers = make(map[string]string)
				headers.Each(func(k, v script.Value) bool {
					if k.Kind() == script.KindString {
						req.Headers[k.Str()] = v.Str()
					}
					return true
				})
			}

			if opts.Field("has_callback").Bool() {
				e.httpNextID++
				req.CallbackID = e.httpNextID
			}
			e.host.HTTPRequest(req)
			c.Return(req.CallbackID)
			return nil
		},
	}, nil)
}
