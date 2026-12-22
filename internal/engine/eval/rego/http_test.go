// SPDX-FileCopyrightText: Copyright 2025 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package rego provides the rego rule evaluator
package rego_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/engine/eval/rego"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
)

func TestLimitedDialer(t *testing.T) {
	t.Parallel()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok": 1}`))
	}))
	t.Cleanup(ts.Close)

	ruleDef := `
		package minder
		import rego.v1

		default allow := false
		resp := http.send({"url": "%s", "method": "GET", "raise_error": false})
		allow if {
		  not resp.error
		}
		message := resp.error.message
		`

	// NOTE: these addresses need to resolve, or the client will fail with
	// a timeout resolving the address, rather than a blocked error.
	tests := []struct {
		name    string
		url     string
		wantErr string
	}{{
		name:    "test blocked fetch by name",
		url:     ts.URL,
		wantErr: "remote address is not public",
	}, {
		name: "google.com not blocked",
		url:  "http://www.google.com",
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			eval, err := rego.NewRegoEvaluator(
				&minderv1.RuleType_Definition_Eval_Rego{
					Type: rego.DenyByDefaultEvaluationType.String(),
					Def:  fmt.Sprintf(ruleDef, tt.url),
				},
			)
			require.NoError(t, err, "could not create evaluator")

			emptyPol := map[string]any{}

			res, err := eval.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{})

			if tt.wantErr == "" {
				require.NoError(t, err, "expected no error")
				require.NotNil(t, res, "expected a result")
				return
			}

			require.Equal(t, &interfaces.EvaluationResult{
				Output: `Get "` + tt.url + `": remote address is not public`,
			}, res)
			require.ErrorIs(t, err, interfaces.ErrEvaluationFailed)
			detailErr := err.(interfaces.EvalError)
			require.Contains(t, detailErr.Details(), tt.wantErr)
		})
	}
}

func TestLimitedDialerBlocksBeforeConnect(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	var accepted atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			accepted.Add(1)
			_ = conn.Close()
		}
	}()

	cli := &http.Client{Transport: rego.LimitedDialer(nil)}
	_, err = cli.Get("http://" + ln.Addr().String() + "/secret")
	require.ErrorContains(t, err, "remote address is not public")

	require.NoError(t, ln.Close())
	<-done
	require.Zero(t, accepted.Load(), "non-public target must be blocked before TCP connect")
}

func TestLimitedDialerClosedNonPublicPortDoesNotLeakState(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	cli := &http.Client{Transport: rego.LimitedDialer(nil)}
	_, err = cli.Get("http://" + addr + "/probe")
	require.ErrorContains(t, err, "remote address is not public")
}

type trackingConn struct {
	remote net.Addr
	closed atomic.Bool
}

func (*trackingConn) Read([]byte) (int, error)         { return 0, nil }
func (*trackingConn) Write(b []byte) (int, error)      { return len(b), nil }
func (c *trackingConn) Close() error                   { c.closed.Store(true); return nil }
func (c *trackingConn) LocalAddr() net.Addr            { return c.remote }
func (c *trackingConn) RemoteAddr() net.Addr           { return c.remote }
func (*trackingConn) SetDeadline(time.Time) error      { return nil }
func (*trackingConn) SetReadDeadline(time.Time) error  { return nil }
func (*trackingConn) SetWriteDeadline(time.Time) error { return nil }

func TestLimitedDialerClosesBlockedCustomConn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		remote  net.Addr
		wantErr string
	}{
		{
			name:    "non-public TCP address",
			remote:  &net.TCPAddr{IP: net.ParseIP("10.0.0.1"), Port: 80},
			wantErr: "remote address is not public",
		},
		{
			name:    "non-TCP address",
			remote:  &net.UnixAddr{Name: "/tmp/test.sock", Net: "unix"},
			wantErr: "remote address is not a TCP address",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			conn := &trackingConn{remote: tt.remote}
			base := &http.Transport{
				DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
					return conn, nil
				},
			}

			cli := &http.Client{Transport: rego.LimitedDialer(base)}
			_, err := cli.Get("http://example.com/")
			require.ErrorContains(t, err, tt.wantErr)
			require.True(t, conn.closed.Load(), "blocked connection must be closed")
		})
	}
}
