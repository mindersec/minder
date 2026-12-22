// SPDX-FileCopyrightText: Copyright 2025 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package rego provides the rego rule evaluator
package rego

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

var (
	blockedRequests metric.Int64Counter
	metricsInit     sync.Once

	errNonPublicIP   = errors.New("remote address is not public")
	errNonTCPAddress = errors.New("remote address is not a TCP address")
)

type dialContextFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

// LimitedDialer is an HTTP Dialer (Rego topdowmn.CustomizeRoundTripper) which
// allows us to limit the destination of dialed requests to block specific
// network ranges (such as RFC1918 space). It resolves addresses normally and
// validates resolved remote IPs before connect(2) when using the standard
// dialer, or checks conn.RemoteAddr() and closes blocked connections when a
// custom transport DialContext is supplied.
func LimitedDialer(transport *http.Transport) http.RoundTripper {
	metricsInit.Do(func() {
		meter := otel.Meter("minder")
		var err error
		blockedRequests, err = meter.Int64Counter(
			"rego.http.blocked_requests",
			metric.WithDescription("Number of Rego requests to private addresses blocked during evaluation"),
		)
		if err != nil {
			zerolog.Ctx(context.Background()).Warn().Err(err).Msg("Creating counter for blocked requests failed")
		}
	})
	useControlDialer := transport == nil || transport.DialContext == nil
	if transport == nil {
		var ok bool
		transport, ok = http.DefaultTransport.(*http.Transport)
		if !ok {
			transport = &http.Transport{}
		}
	}
	transport = transport.Clone()
	if useControlDialer {
		transport.DialContext = controlPublicOnlyDialer()
	} else {
		transport.DialContext = publicOnlyDialer(transport.DialContext)
	}
	return transport
}

func recordBlockedRequest(ctx context.Context) {
	// We do not need to lock because blockedRequests is initialized in a sync.Once
	// which is called before this method.
	if blockedRequests != nil {
		blockedRequests.Add(ctx, 1)
	}
}

func controlPublicOnlyDialer() dialContextFunc {
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			if !strings.HasPrefix(network, "tcp") {
				return errNonTCPAddress
			}
			addrPort, err := netip.ParseAddrPort(address)
			if err != nil {
				return errNonPublicIP
			}
			ip := net.IP(addrPort.Addr().WithZone("").Unmap().AsSlice())
			if NonPublicIP(ip) {
				return errNonPublicIP
			}
			return nil
		},
	}

	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, addr)
		if err != nil {
			if errors.Is(err, errNonPublicIP) {
				recordBlockedRequest(ctx)
				// Intentionally do not leak address resolution information.
				return nil, errNonPublicIP
			}
			if errors.Is(err, errNonTCPAddress) {
				return nil, errNonTCPAddress
			}
			return nil, err
		}
		return conn, nil
	}
}

func publicOnlyDialer(baseDialer dialContextFunc) dialContextFunc {
	if baseDialer == nil {
		return controlPublicOnlyDialer()
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := baseDialer(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		remote, ok := conn.RemoteAddr().(*net.TCPAddr)
		if !ok {
			_ = conn.Close()
			return nil, errNonTCPAddress
		}
		if NonPublicIP(remote.IP) {
			_ = conn.Close()
			recordBlockedRequest(ctx)
			// Intentionally do not leak address resolution information
			return nil, errNonPublicIP
		}
		return conn, nil
	}
}

// Documented in RFC 6598
// May be used by e.g. Tailscale or Alibaba Cloud as "private"
var cgNatPrefix = net.IPNet{
	IP:   net.IP([]byte{100, 64, 0, 0}),
	Mask: net.CIDRMask(10, 32),
}

// Documented in RFC 6052
// There are many other ways to NAT64, so this is not completely authoritative.
var nat64Prefix = net.IPNet{
	IP:   net.ParseIP("64:ff9b::"),
	Mask: net.CIDRMask(96, 128),
}

// NonPublicIP returns true if the IP is one of the assigned ranges for local /
// non-internet communication.  This is somewhat heuristic, but protects calling
// most services accessible to Minder but not to the public internet.
func NonPublicIP(ip net.IP) bool {
	return !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsPrivate() || cgNatPrefix.Contains(ip) || nat64Prefix.Contains(ip)
}
