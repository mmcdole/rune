//go:build !unix

package ctl

// Listen returns ErrUnsupported on non-Unix platforms.
func Listen(stateDir, name string, backend Backend, readOnly bool) (*Server, error) {
	return nil, ErrUnsupported
}
