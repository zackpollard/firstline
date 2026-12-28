package web

import (
	"encoding/base64"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
)

// An address is something that the model can write to anybody, so it's kept short.
const (
	MaxAddress = 1000 // bytes of a whole address
	MaxQuery   = 200  // bytes of the part after its question mark
)

// Refused is why an address or a text may not leave, in words for the model. Nothing was sent.
type Refused string

func (r Refused) Error() string { return string(r) }

func refuse(format string, args ...any) error { return Refused(fmt.Sprintf(format, args...)) }

const useInstead = "Only public pages can be read. For something inside, use http_check or a command on a runner."

// Guard knows what mustn't leave, besides what gives itself away by its shape.
type Guard struct {
	Secrets redact.Exact // the values of stored secrets
	Names   []string     // what only people inside know, such as the names of runners
}

// Normal returns the one form of an address that rules are matched against and that's asked for,
// or says why it's refused.
func Normal(address string) (string, error) { return Guard{}.Address(address) }

// Address is Normal, and also refuses what the guard knows.
func (g Guard) Address(address string) (string, error) {
	address = strings.TrimSpace(address)
	if len(address) > MaxAddress {
		return "", refuse("The address has %d bytes, and %d is the most.", len(address), MaxAddress)
	}
	if strings.IndexFunc(address, unseen) >= 0 {
		return "", refuse("The address holds a character that can't be seen. Write it without.")
	}
	u, err := url.Parse(address)
	if err != nil { // the error repeats the address
		return "", refuse("That isn't a web address. Give a whole one, such as https://docs.example.com/restart.")
	}
	normal, err := form(u)
	if err != nil {
		return "", err
	}
	if len(normal) > MaxAddress {
		return "", refuse("The address has %d bytes when it's written out, and %d is the most.", len(normal), MaxAddress)
	}
	if _, query, _ := strings.Cut(normal, "?"); len(query) > MaxQuery {
		return "", refuse("The part of the address after the question mark has %d bytes, and %d is the most. Leave out what the page doesn't need.", len(query), MaxQuery)
	}
	if err := g.Check(address); err != nil {
		return "", err
	}
	if normal != address {
		if err := g.Check(normal); err != nil {
			return "", err
		}
	}
	return normal, nil
}

// form is an address in its normal form. It refuses what no page is read from, whoever asks for it.
func form(u *url.URL) (string, error) {
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" || u.Host == "" {
		return "", refuse("Give a whole address that starts with https:// or http://.")
	}
	if u.User != nil {
		return "", refuse("The address holds a user name or password before the @. Pages are read without signing in, so leave that out.")
	}
	host, err := publicHost(u.Hostname())
	if err != nil {
		return "", err
	}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return "", refuse("The address has a port that doesn't exist.")
		}
		if scheme == "https" && port != 443 || scheme == "http" && port != 80 {
			host += ":" + strconv.FormatUint(port, 10)
		}
	}
	normal := scheme + "://" + host + pathOf(u.EscapedPath())
	if u.RawQuery != "" {
		normal += "?" + respell(u.RawQuery, "/?")
	}
	return normal, nil
}

var (
	// Browsers do the same, except that a name may have an underscore or two hyphens here.
	names    = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.StrictDomainName(false), idna.CheckHyphens(false))
	hostName = regexp.MustCompile(`^(?:[a-z0-9_-]{1,63}\.)*[a-z0-9_-]{1,63}$`)
	// number is a last part that makes some programs read the whole name as an IP address.
	number = regexp.MustCompile(`(?:^|\.)(?:[0-9]+|0x[0-9a-f]*)$`)
	// These never belong to anybody on the internet.
	privateEnds = []string{".local", ".localhost", ".localdomain", ".lan", ".home", ".home.arpa", ".internal", ".intranet", ".private", ".corp"}
)

func publicHost(host string) (string, error) {
	private := refuse("That is a private address. %s", useInstead)
	ip, err := netip.ParseAddr(host)
	if err != nil {
		host, err = names.ToASCII(host)
		// What it makes of broken letters isn't a name that it takes back.
		if again, wrong := names.ToASCII(host); wrong != nil || again != host {
			host = ""
		}
		host = strings.TrimSuffix(host, ".")
		if err != nil || host == "" {
			return "", refuse("The address doesn't name a host that can exist.")
		}
		ip, err = netip.ParseAddr(host)
	}
	if err == nil {
		if ip = ip.Unmap(); ip.Zone() != "" || !outbound.Public(ip) {
			return "", private
		}
		if ip.Is6() {
			return "[" + ip.String() + "]", nil
		}
		return ip.String(), nil
	}
	if len(host) > 253 || number.MatchString(host) || !hostName.MatchString(host) {
		return "", refuse("The address doesn't name a host that can exist.")
	}
	if !strings.Contains(host, ".") || endsIn(host, privateEnds) {
		return "", private
	}
	return host, nil
}

func endsIn(host string, ends []string) bool {
	return slices.ContainsFunc(ends, func(end string) bool { return strings.HasSuffix(host, end) })
}

// pathOf keeps an escaped slash, because some sites have one inside a name. Where dots or more slashes
// hide behind it, the path is what most sites make of it.
func pathOf(escaped string) string {
	parts := strings.Split(escaped, "/")
	for i, part := range parts {
		parts[i] = respell(part, "")
	}
	kept, plain := cleanPath(strings.Join(parts, "/")), cleanPath(respell(escaped, "/"))
	if domain.PageForRules(kept) != plain {
		return plain
	}
	return kept
}

// respell writes each character of a path or query in one way. A character that means the same
// with and without its escape loses it: letters, digits, and those in both. For + & ; = that
// depends on the site, so they stay as they're given.
func respell(s, both string) string {
	both += "-._~@:!$'()*,"
	const bare = "+&;="
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c, plain := s[i], strings.IndexByte(bare, s[i]) >= 0
		if c == '%' && i+2 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				c = byte(n)
				i += 2
			}
		}
		letter := 'a' <= c|0x20 && c|0x20 <= 'z' || '0' <= c && c <= '9'
		if plain || letter || strings.IndexByte(both, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// cleanPath takes out dots and doubled slashes, which most sites read past. A path can hold a
// whole address, and keeps the slashes of that.
func cleanPath(p string) string {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	var out []string
	for i, part := range parts {
		last := i == len(parts)-1
		switch {
		case part == "." || part == "..":
			if part == ".." && len(out) > 0 {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		case part == "" && !last && (len(out) == 0 || !strings.HasSuffix(out[len(out)-1], ":")):
		default:
			out = append(out, part)
		}
	}
	return "/" + strings.Join(out, "/")
}

// This common parser diagnostic looks like an assignment.
var diagnostic = regexp.MustCompile(`(?i)invalid token: expected\b`)

// Check refuses a credential, a private address or a name from inside.
func (g Guard) Check(text string) error {
	forms := spellings(text)
	for _, s := range forms {
		plain := diagnostic.ReplaceAllString(strings.ReplaceAll(s, "%5Bredacted%5D", "[redacted]"), "")
		if g.Secrets.Contains(s) || redact.Secrets(plain) != plain {
			return refuse("Take out the password or key, even if it's encoded. Others can see the address or search.")
		}
	}
	return g.inside(forms)
}

var (
	escape = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)
	packed = []*regexp.Regexp{regexp.MustCompile(`[A-Za-z0-9_-]{10,}`), regexp.MustCompile(`[A-Za-z0-9+/]{10,}`)}
)

// unescaped is a text with fewer and fewer escapes of a URL in it, starting with all of them.
func unescaped(text string) []string {
	forms := []string{text}
	for range 3 {
		plain := escape.ReplaceAllStringFunc(strings.ReplaceAll(text, "+", " "), func(s string) string {
			n, _ := strconv.ParseUint(s[1:], 16, 8)
			return string([]byte{byte(n)})
		})
		if plain == text {
			break
		}
		forms = append(forms, plain)
		text = plain
	}
	return forms
}

// spellings adds what's in base64 in any of them. It can start in the middle of a longer word.
func spellings(text string) []string {
	forms := unescaped(text)
	for _, form := range forms {
		for i, encoding := range []*base64.Encoding{base64.RawURLEncoding, base64.RawStdEncoding} {
			for _, run := range packed[i].FindAllString(form, -1) {
				for skip := range 4 {
					part := run[skip:]
					if len(part)%4 == 1 {
						part = part[:len(part)-1]
					}
					if plain, err := encoding.DecodeString(part); err == nil {
						forms = append(forms, string(plain))
					}
				}
			}
		}
	}
	return forms
}

var (
	carrier = netip.MustParsePrefix("100.64.0.0/10")
	ipv4    = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	ipv6    = regexp.MustCompile(`[0-9A-Fa-f]*(?::[0-9A-Fa-f]*){2,7}`)
	dotted  = regexp.MustCompile(`[\p{L}\p{N}_.-]+`)
	// Programs keep their own folder in a setting that ends like the name of a host at home.
	setting = regexp.MustCompile(`(?:^|\.)(?:java|jdk|jre|user|path|catalina|gradle|maven|groovy|kotlin|scala|spark|hadoop|kafka|solr|jetty|tomcat|jboss|wildfly|karaf|sonar|jenkins|elasticsearch|opensearch)\.home$`)
	// A single word is only a host name in an address.
	hostInText = regexp.MustCompile(`(?i)\bhttps?://([\p{L}\p{N}_。｡．.-]+)`)
)

func (g Guard) inside(forms []string) error {
	for _, form := range forms {
		for _, s := range slices.Concat(ipv4.FindAllString(form, -1), ipv6.FindAllString(form, -1)) {
			if ip, err := netip.ParseAddr(s); err == nil && s != "::" && (ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLoopback() || ip.IsUnspecified() || carrier.Contains(ip.Unmap())) {
				return refuse("Take out the private address. " + useInstead)
			}
		}
		for _, m := range hostInText.FindAllStringSubmatch(form, -1) {
			host := strings.TrimSuffix(strings.ToLower(m[1]), ".")
			if !strings.ContainsAny(host, ".。｡．") || endsIn(host, privateEnds) {
				return refuse("Take out the private host name. " + useInstead)
			}
		}
		for _, at := range dotted.FindAllStringIndex(form, -1) {
			s := strings.ToLower(strings.TrimRight(form[at[0]:at[1]], "."))
			switch s {
			case "rc.local", "jail.local", "fail2ban.local", "threading.local":
				continue
			}
			// Code and settings such as local() and java.home, and files such as jail.d/sshd.local.
			before := form[:at[0]]
			if strings.HasPrefix(form[at[1]:], "()") || setting.MatchString(s) ||
				strings.HasSuffix(s, ".local") && strings.HasSuffix(before, "/") && !strings.HasSuffix(before, "//") {
				continue
			}
			if s == "localhost" || endsIn(s, privateEnds) && s[0] != '.' {
				return refuse("Take out the private host name. " + useInstead)
			}
		}
		words := strings.ToLower(form)
		for _, name := range g.Names {
			if holds(words, strings.ToLower(strings.TrimSpace(name))) {
				return refuse("Take out the runner name. Others can see the address or search. " + useInstead)
			}
		}
	}
	return nil
}

// holds reports whether a text has a name as whole words.
func holds(text, name string) bool {
	for at := 0; name != ""; {
		i := strings.Index(text[at:], name)
		if i < 0 {
			return false
		}
		i += at
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		after, _ := utf8.DecodeRuneInString(text[i+len(name):])
		if !inName(before) && !inName(after) {
			return true
		}
		at = i + 1
	}
	return false
}

// A hyphen belongs to a name, so that a runner called web isn't found in web-server.
func inName(r rune) bool {
	return r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}
