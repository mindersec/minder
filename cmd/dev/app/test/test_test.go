// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/pkg/ruletest"
)

func TestCmdTest_ExitCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		files      map[string]string // filename -> content
		args       []string          // arguments to mindev test (e.g. "--output junit")
		wantErrMsg string            // expected error substring, or empty if success expected
	}{
		{
			name: "only malformed returns non-zero",
			files: map[string]string{
				"broken_test.star": "this is invalid starlark syntax\n",
			},
			wantErrMsg: "one or more test files failed to load",
		},
		{
			name: "malformed plus passing returns non-zero",
			files: map[string]string{
				"broken_test.star": "this is invalid starlark syntax\n",
				"pass_test.star":   "def test_pass():\n  assert.eq(1, 1)\n",
			},
			wantErrMsg: "one or more test files failed to load",
		},
		{
			name: "malformed with junit output returns non-zero",
			files: map[string]string{
				"broken_test.star": "this is invalid starlark syntax\n",
			},
			args:       []string{"--output", "junit"},
			wantErrMsg: "one or more test files failed to load",
		},
		{
			name: "valid passing files return zero",
			files: map[string]string{
				"pass_test.star": "def test_pass():\n  assert.eq(1, 1)\n",
			},
			wantErrMsg: "",
		},
		{
			name: "valid failing files return non-zero",
			files: map[string]string{
				"fail_test.star": "def test_fail():\n  assert.eq(1, 2)\n",
			},
			wantErrMsg: "one or more tests failed",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tmpDir := t.TempDir()

			var paths []string
			for filename, content := range tt.files {
				filePath := filepath.Join(tmpDir, filename)
				if err := os.WriteFile(filePath, []byte(content), 0600); err != nil {
					t.Fatalf("failed to write test file: %v", err)
				}
				paths = append(paths, filePath)
			}

			cmd := CmdTest()
			cmd.SetArgs(append(paths, tt.args...))

			err := cmd.Execute()
			if tt.wantErrMsg != "" {
				if err == nil {
					t.Fatalf("expected Execute() to return an error containing %q, got nil", tt.wantErrMsg)
				}
				if err.Error() != tt.wantErrMsg {
					t.Errorf("unexpected error message: got %q, want %q", err.Error(), tt.wantErrMsg)
				}
			} else {
				if err != nil {
					t.Fatalf("expected Execute() to succeed, got error: %v", err)
				}
			}
		})
	}
}

func TestCmdTest_JUnitLoadErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		files        map[string]string
		wantTests    int
		wantErrors   int
		wantFailures int
		wantErr      string
	}{
		{
			name:      "passing file",
			files:     map[string]string{"pass_test.star": "def test_pass():\n  assert.eq(1, 1)\n"},
			wantTests: 1,
		},
		{
			name:      "malformed file",
			files:     map[string]string{"broken_test.star": "this is invalid starlark syntax\n"},
			wantTests: 1, wantErrors: 1, wantErr: "one or more test files failed to load",
		},
		{
			name:      "invalid test signature",
			files:     map[string]string{"broken_test.star": "def test_requires_argument(arg):\n  pass\n"},
			wantTests: 1, wantErrors: 1, wantErr: "one or more test files failed to load",
		},
		{
			name: "malformed and passing",
			files: map[string]string{
				"broken_test.star": "this is invalid starlark syntax\n",
				"pass_test.star":   "def test_pass():\n  assert.eq(1, 1)\n",
			},
			wantTests: 2, wantErrors: 1, wantErr: "one or more test files failed to load",
		},
		{
			name: "malformed and failing",
			files: map[string]string{
				"broken_test.star": "this is invalid starlark syntax\n",
				"fail_test.star":   "def test_fail():\n  assert.eq(1, 2)\n",
			},
			wantTests: 2, wantErrors: 1, wantFailures: 1, wantErr: "one or more tests failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for name, content := range tt.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0600))
			}

			reportPath := filepath.Join(dir, "report.xml")
			var out, stderr bytes.Buffer
			cmd := CmdTest()
			cmd.SetArgs([]string{dir, "--output", "junit", "--junit-file", reportPath})
			cmd.SetOut(&out)
			cmd.SetErr(&stderr)
			err := cmd.Execute()
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tt.wantErr)
			}

			var report ruletest.JUnitTestSuites
			require.NoError(t, xml.Unmarshal(out.Bytes(), &report))
			require.Equal(t, tt.wantTests, report.Tests)
			require.Equal(t, tt.wantErrors, report.Errors)
			require.Equal(t, tt.wantFailures, report.Failures)
			fileReport, err := os.ReadFile(reportPath)
			require.NoError(t, err)
			require.Equal(t, out.Bytes(), fileReport)

			if tt.wantErrors > 0 {
				require.Contains(t, stderr.String(), "broken_test.star")
				var loadSuite *ruletest.JUnitTestSuite
				for i := range report.TestSuites {
					if report.TestSuites[i].File == filepath.Join(dir, "broken_test.star") {
						loadSuite = &report.TestSuites[i]
						break
					}
				}
				require.NotNil(t, loadSuite)
				require.Equal(t, 1, loadSuite.Errors)
				require.Len(t, loadSuite.TestCases, 1)
				require.NotNil(t, loadSuite.TestCases[0].Error)
				require.Contains(t, loadSuite.TestCases[0].Error.Body, "broken_test.star")
				if loadSuite.Properties != nil {
					for _, property := range *loadSuite.Properties {
						if property.Name == "coverage.statements.pct" {
							require.Equal(t, "0", property.Value)
						}
					}
				}
			}
		})
	}
}

type fakeJUnitWriteCloser struct {
	buf      bytes.Buffer
	writeErr error
	closeErr error
	closed   bool
}

func (f *fakeJUnitWriteCloser) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return f.buf.Write(p)
}

func (f *fakeJUnitWriteCloser) Close() error {
	f.closed = true
	return f.closeErr
}

func TestWriteAndCloseJUnit(t *testing.T) {
	t.Parallel()

	writeErr := errors.New("disk full")
	closeErr := errors.New("close failed")

	tests := []struct {
		name     string
		writeErr error
		closeErr error
		wantErr  error
	}{
		{
			name: "writes junit xml and closes writer",
		},
		{
			name:     "returns write error and closes writer",
			writeErr: writeErr,
			wantErr:  writeErr,
		},
		{
			name:     "returns close error after write succeeds",
			closeErr: closeErr,
			wantErr:  closeErr,
		},
		{
			name:     "returns write error when both write and close fail",
			writeErr: writeErr,
			closeErr: closeErr,
			wantErr:  writeErr,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dst := &fakeJUnitWriteCloser{
				writeErr: tc.writeErr,
				closeErr: tc.closeErr,
			}
			err := writeAndCloseJUnit(dst, []ruletest.TestRun{})
			require.True(t, dst.closed)

			if tc.wantErr == nil {
				require.NoError(t, err)
				require.Contains(t, dst.buf.String(), "<testsuites>")
				return
			}
			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}
