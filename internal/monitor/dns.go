package monitor

import (
	"context"
	"fmt"
	"net"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
)

func dnsProbe(ctx context.Context, c domain.MonitorConfig, o outbound.Options) error {
	dial := outbound.Dialer(o)
	resolver := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		if c.Resolver != "" {
			address = c.Resolver
		}
		return dial(ctx, network, address)
	}}
	values, err := records(ctx, &resolver, c)
	if err != nil {
		return err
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
	return fmt.Errorf("expected %s record was missing", c.RecordType)
}

func sameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

func records(ctx context.Context, r *net.Resolver, c domain.MonitorConfig) ([]string, error) {
	var out []string
	switch c.RecordType {
	case "A", "AAAA":
		network := "ip4"
		if c.RecordType == "AAAA" {
			network = "ip6"
		}
		ips, err := r.LookupIP(ctx, network, c.Hostname)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			out = append(out, ip.String())
		}
	case "CNAME":
		name, err := r.LookupCNAME(ctx, c.Hostname)
		if err != nil {
			return nil, err
		}
		if !sameName(name, c.Hostname) {
			out = append(out, name)
		}
	case "MX":
		mx, err := r.LookupMX(ctx, c.Hostname)
		if err != nil {
			return nil, err
		}
		for _, record := range mx {
			out = append(out, record.Host)
		}
	case "TXT":
		return r.LookupTXT(ctx, c.Hostname)
	}
	return out, nil
}
