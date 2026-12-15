// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestPrintProto(t *testing.T) {
	t.Parallel()

	repo := &minderv1.Repository{
		Owner: "mindersec",
		Name:  "minder",
	}

	t.Run("JSON format writes to OutOrStdout", func(t *testing.T) {
		t.Parallel()
		cmd := &cobra.Command{}
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)

		err := cli.PrintProto(cmd, "json", repo)
		require.NoError(t, err)

		var parsed map[string]any
		err = json.Unmarshal(buf.Bytes(), &parsed)
		require.NoError(t, err)
		assert.Equal(t, "mindersec", parsed["owner"])
		assert.Equal(t, "minder", parsed["name"])
	})

	t.Run("YAML format writes to OutOrStdout", func(t *testing.T) {
		t.Parallel()
		cmd := &cobra.Command{}
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)

		err := cli.PrintProto(cmd, "yaml", repo)
		require.NoError(t, err)

		var parsed map[string]any
		err = yaml.Unmarshal(buf.Bytes(), &parsed)
		require.NoError(t, err)
		assert.Equal(t, "mindersec", parsed["owner"])
		assert.Equal(t, "minder", parsed["name"])
	})

	t.Run("unsupported format returns error", func(t *testing.T) {
		t.Parallel()
		cmd := &cobra.Command{}
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)

		err := cli.PrintProto(cmd, "xml", repo)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported output format")
	})
}

func TestPrintMultiProtoYAML(t *testing.T) {
	t.Parallel()

	repos := []*minderv1.Repository{
		{Owner: "owner1", Name: "repo1"},
		{Owner: "owner2", Name: "repo2"},
	}

	cmd := &cobra.Command{}
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)

	err := cli.PrintMultiProtoYAML(cmd, repos)
	require.NoError(t, err)

	out := buf.String()
	assert.Contains(t, out, "name: repo1")
	assert.Contains(t, out, "owner: owner1")
	assert.Contains(t, out, "name: repo2")
	assert.Contains(t, out, "owner: owner2")
	assert.Contains(t, out, "---")
}

type failingWriter struct {
	err    error
	writes int
	failAt int
}

func (w *failingWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes >= w.failAt {
		return 0, w.err
	}
	return len(p), nil
}

func TestPrintProtoWriteError(t *testing.T) {
	t.Parallel()

	writeErr := errors.New("output destination unavailable")
	for _, format := range []string{"json", "yaml"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			cmd := &cobra.Command{}
			cmd.SetOut(&failingWriter{err: writeErr, failAt: 1})

			err := cli.PrintProto(cmd, format, &minderv1.Repository{Name: "example"})
			require.ErrorIs(t, err, writeErr)
		})
	}
}

func TestPrintMultiProtoYAMLWriteError(t *testing.T) {
	t.Parallel()

	writeErr := errors.New("output destination unavailable")
	for _, tc := range []struct {
		name   string
		failAt int
	}{
		{name: "document separator", failAt: 1},
		{name: "document payload", failAt: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := &cobra.Command{}
			writer := &failingWriter{err: writeErr, failAt: tc.failAt}
			cmd.SetOut(writer)

			err := cli.PrintMultiProtoYAML(cmd, []*minderv1.Repository{{Name: "example"}})
			require.ErrorIs(t, err, writeErr)
			assert.Equal(t, tc.failAt, writer.writes)
		})
	}
}
