//go:build !darwin

package pool

import "errors"

var errStrictOnly = errors.New("Trusted mode requires explicit owner approval on macOS")

func loadApproval(*Pool)            {}
func checkApproval(Policy) error    { return errStrictOnly }
func SetTrusted(string, bool) error { return errStrictOnly }
