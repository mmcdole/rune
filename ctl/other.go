//go:build !unix

package ctl

import "context"

// Listen returns ErrUnsupported on non-Unix platforms.
func Listen(stateDir, name string, backend Backend) (*Server, error) {
	return nil, ErrUnsupported
}

// NewClient returns an unsupported Client on non-Unix platforms.
func NewClient(socketPath string) *Client {
	return &Client{unsupported: true}
}

// List returns ErrUnsupported on non-Unix platforms.
func List(ctx context.Context, stateDir string) ([]Status, error) {
	return nil, ErrUnsupported
}
