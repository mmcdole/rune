package ctl

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	// controlBaseURL is a synthetic host used for HTTP requests sent over a
	// Unix domain socket transport.
	controlBaseURL = "http://rune"

	maxStreamLineBytes = 1 << 20 // 1 MiB per NDJSON entry
)

// Client calls a running Rune instance's control socket.
type Client struct {
	httpClient  *http.Client
	unsupported bool
}

// NewClientForName validates name and creates a Client targeting
// <stateDir>/ctl/<name>.sock.
func NewClientForName(stateDir, name string) (*Client, error) {
	sockPath, err := SocketPath(stateDir, name)
	if err != nil {
		return nil, err
	}
	return NewClient(sockPath), nil
}

// Status fetches GET /status from the control socket.
func (c *Client) Status(ctx context.Context) (Status, error) {
	if c.unsupported {
		return Status{}, ErrUnsupported
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, controlBaseURL+"/status", nil)
	if err != nil {
		return Status{}, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Status{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return Status{}, decodeAPIError(resp)
	}
	var st Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return Status{}, fmt.Errorf("decode status response: %w", err)
	}
	return st, nil
}

// Send submits lines via POST /send and returns the session's sequence cursor.
func (c *Client) Send(ctx context.Context, payload SendRequest) (SendResponse, error) {
	if c.unsupported {
		return SendResponse{}, ErrUnsupported
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return SendResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, controlBaseURL+"/send", bytes.NewReader(body))
	if err != nil {
		return SendResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return SendResponse{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return SendResponse{}, decodeAPIError(resp)
	}
	var out SendResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return SendResponse{}, fmt.Errorf("decode send response: %w", err)
	}
	return out, nil
}

// Output fetches a buffered snapshot via GET /output (follow=0).
func (c *Client) Output(ctx context.Context, q OutputQuery) ([]Entry, error) {
	if c.unsupported {
		return nil, ErrUnsupported
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, outputURL(q, false), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, decodeAPIError(resp)
	}
	var entries []Entry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, fmt.Errorf("decode output response: %w", err)
	}
	if entries == nil {
		entries = []Entry{}
	}
	return entries, nil
}

// Follow streams buffered and live entries via GET /output?follow=1, invoking
// onEntry for each decoded NDJSON line until the server closes the stream,
// ctx is cancelled, or onEntry returns a non-nil error.
func (c *Client) Follow(ctx context.Context, q OutputQuery, onEntry func(Entry) error) error {
	if c.unsupported {
		return ErrUnsupported
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, outputURL(q, true), nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return decodeAPIError(resp)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), maxStreamLineBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var entry Entry
		if err := json.Unmarshal(line, &entry); err != nil {
			return fmt.Errorf("decode output entry: %w", err)
		}
		if err := onEntry(entry); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}

func outputURL(q OutputQuery, follow bool) string {
	params := url.Values{}
	if q.HasLast {
		params.Set("last", strconv.Itoa(q.Last))
	}
	if q.Since > 0 {
		params.Set("since", strconv.FormatUint(q.Since, 10))
	}
	if follow {
		params.Set("follow", "1")
	}
	if encoded := params.Encode(); encoded != "" {
		return controlBaseURL + "/output?" + encoded
	}
	return controlBaseURL + "/output"
}

func decodeAPIError(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	var er ErrorResponse
	if err := json.Unmarshal(data, &er); err == nil && er.Error != "" {
		return &APIError{StatusCode: resp.StatusCode, Message: er.Error}
	}
	msg := strings.TrimSpace(string(data))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &APIError{StatusCode: resp.StatusCode, Message: msg}
}
