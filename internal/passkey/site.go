package passkey

import (
	"net/url"
	"strings"
)

// At is the site at the address that people use. Where browsers have no passkeys, it's the zero Site,
// which takes nothing: without encryption, except on the computer itself, and at an IP address.
func At(public *url.URL) Site {
	if public == nil {
		return Site{}
	}
	// A browser writes names in lower case, and in punycode, which the settings insist on.
	host := strings.ToLower(public.Hostname())
	local := host == "localhost" || strings.HasSuffix(host, ".localhost")
	// A name whose last part is a number is an address of version 4, and one with a colon of version 6.
	number := strings.Trim(host[strings.LastIndexByte(host, '.')+1:], "0123456789") == ""
	if public.Scheme != "https" && !local || number || strings.Contains(host, ":") {
		return Site{}
	}
	origin := public.Scheme + "://" + host
	if port := public.Port(); port != "" && port != map[string]string{"https": "443", "http": "80"}[public.Scheme] {
		origin += ":" + port
	}
	return Site{Domain: host, Origin: origin}
}
