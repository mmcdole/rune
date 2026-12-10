//go:build !unix

package ctl

import "context"

// NewClient returns an unsupported Client on non-Unix platforms.
func NewClient(socketPath string) *Client {
	return &Client{unsupported: true}
}

// List returns ErrUnsupported on non-Unix platforms.
func List(ctx context.Context, stateDir string) ([]Status, error) {
	return nil, ErrUnsupported
}
