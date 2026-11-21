package api

import "time"

// SetNow moves the signed-URL clock; the returned func restores it.
func SetNow(f func() time.Time) (restore func()) {
	old := timeNow
	timeNow = f
	return func() { timeNow = old }
}
