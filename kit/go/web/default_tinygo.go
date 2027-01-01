//go:build tinygo

package web

import "net/http"

// TinyGo's transport has no way to register anything, and no library knows its type. A client of a library's
// own has to be given Transport.
func init() { http.DefaultClient.Transport = Transport{} }
