package probe

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
)

func (o Options) dns(ctx context.Context, c domain.MonitorConfig) error {
	host, port, _ := net.SplitHostPort(c.Resolver)
	if err := o.allow(host, port); err != nil {
		return err
	}
	dial := outbound.Dialer(outbound.Options{Timeout: o.Timeout})
	var asked atomic.Bool
	resolver := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		asked.Store(true)
		if c.Resolver != "" {
			address = c.Resolver
		}
		return dial(ctx, network, address)
	}}
	// Without the final dot, a name that's gone is tried again under this machine's search
	// domains, where a wildcard may answer. Short names such as "postgres" need those domains.
	name := strings.TrimSuffix(c.Hostname, ".")
	if strings.Contains(name, ".") {
		name += "."
	}
	values, err := records(ctx, &resolver, c.RecordType, name)
	if failed, ok := errors.AsType[*net.DNSError](err); ok {
		failed.Name = c.Hostname
		if c.Resolver != "" {
			failed.Server = c.Resolver // Go names the one in resolv.conf
		}
	}
	if err != nil {
		return err
	}
	if c.Resolver != "" && !asked.Load() {
		return fmt.Errorf("%s is in the hosts file where Firstline runs, so %s was never asked", c.Hostname, c.Resolver)
	}
	if len(values) == 0 {
		return fmt.Errorf("no %s records found", c.RecordType)
	}
	for _, v := range values {
		if c.ExpectRecord == "" || v == c.ExpectRecord {
			return nil
		}
		switch c.RecordType {
		case "MX", "CNAME":
			if sameName(v, c.ExpectRecord) {
				return nil
			}
		case "A", "AAAA":
			if net.ParseIP(v).Equal(net.ParseIP(c.ExpectRecord)) {
				return nil
			}
		}
	}
	// DNS data can hold any bytes, so quote it.
	return fmt.Errorf("found %s records %.100q, not %q", c.RecordType, values[:min(len(values), 5)], c.ExpectRecord)
}

func sameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

func records(ctx context.Context, r *net.Resolver, kind, name string) ([]string, error) {
	var out []string
	switch kind {
	case "A", "AAAA":
		network := "ip4"
		if kind == "AAAA" {
			network = "ip6"
		}
		ips, err := r.LookupIP(ctx, network, name)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			out = append(out, ip.String())
		}
	case "CNAME":
		target, err := r.LookupCNAME(ctx, name)
		if err != nil {
			return nil, err
		}
		if !sameName(target, name) {
			out = append(out, target)
		}
	case "MX":
		mx, err := r.LookupMX(ctx, name)
		if err != nil {
			return nil, err
		}
		for _, record := range mx {
			out = append(out, record.Host)
		}
	case "TXT":
		return r.LookupTXT(ctx, name)
	default:
		return nil, fmt.Errorf("can't look up %q records, only A, AAAA, CNAME, MX and TXT", kind)
	}
	return out, nil
}
