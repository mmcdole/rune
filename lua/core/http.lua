-- HTTP
-- Asynchronous HTTP requests with callbacks.
--
-- Go owns the transport (rune._http): a request runs off the session
-- goroutine, and its outcome comes back through rune.http._deliver under
-- the watchdog like any callback. This file owns the id -> callback map,
-- so pending callbacks die with the VM on /reload.
--
-- API:
--   rune.http.get(url, opts?, callback?)
--   rune.http.post(url, body, opts?, callback?)
--
-- Options:
--   headers = { [name] = value }
--   timeout = seconds
--
-- Notes:
--   callback(response, err): response is {status, body, headers} for any
--   completed request; err is a message when the request itself failed.

rune.http = {}

local pending = {}

local function start(method, url, body, opts, callback)
    if type(opts) == "function" and callback == nil then
        callback, opts = opts, nil
    end
    if type(url) ~= "string" or url == "" then
        rune._raise("rune.http: url must be a non-empty string")
    end
    if opts ~= nil and type(opts) ~= "table" then
        rune._raise("rune.http: opts must be a table")
    end
    if callback ~= nil and type(callback) ~= "function" then
        rune._raise("rune.http: callback must be a function")
    end
    opts = opts or {}
    if opts.headers ~= nil and type(opts.headers) ~= "table" then
        rune._raise("rune.http: opts.headers must be a table")
    end
    if opts.timeout ~= nil and type(opts.timeout) ~= "number" then
        rune._raise("rune.http: opts.timeout must be a number (seconds)")
    end

    local id = rune._http.request({
        method = method,
        url = url,
        body = body,
        headers = opts.headers,
        timeout = opts.timeout,
    })
    if callback then
        pending[id] = callback
    end
end

-- rune.http.get(url, opts?, callback?)
-- opts: { headers = { [name] = value }, timeout = seconds }
-- callback: function(response, err). response is
-- { status, body, headers } on completion (any status code); err is
-- a message when the request itself failed (DNS, timeout, TLS, ...).
-- Both opts and callback are optional; get(url, callback) works.
function rune.http.get(url, opts, callback)
    start("GET", url, nil, opts, callback)
end

-- rune.http.post(url, body, opts?, callback?)
-- body is sent as-is; set a Content-Type header in opts when the
-- server needs one (none is sent by default).
function rune.http.post(url, body, opts, callback)
    if type(body) ~= "string" then
        rune._raise("rune.http.post: body must be a string")
    end
    start("POST", url, body, opts, callback)
end

-- INTERNAL: called by Go when a request completes. Exactly one of
-- response/err is set. Unknown ids - callback-less requests, or
-- requests started before a /reload - are dropped. A throwing
-- callback propagates to the engine's error report.
function rune.http._deliver(id, response, err)
    local cb = pending[id]
    if not cb then
        return
    end
    pending[id] = nil
    cb(response, err)
end
