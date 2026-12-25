//go:build !linux && !darwin

package fsync

import "errors"

func exchange(a, b string) error {
	return errors.New("fsync: atomic directory exchange unavailable on this platform")
}
