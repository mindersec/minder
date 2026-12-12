// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package vulncheck

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbinternal "github.com/mindersec/minder/internal/proto"
)

const multipleRanges = `
{
  "vulns": [
    {
      "id": "GHSA-123",
      "summary": "Summary",
      "details": "Details",
      "aliases": [
        "CVE-2023-39347"
      ],
      "modified": "2023-09-27T15:42:11Z",
      "published": "2023-09-26T18:00:22Z",
      "database_specific": {},
      "references": [],
      "affected": [
        {
          "package": {
            "name": "golang.org/x/text",
            "ecosystem": "Go",
            "purl": "pkg:golang/golang.org/x/text"
          },
          "ranges": [
            {
              "type": "SEMVER",
              "events": [
                {
                  "introduced": "1.13.0"
                },
                {
                  "fixed": "1.13.7"
                }
              ]
            }
          ],
          "database_specific": {
            "source": "Source",
            "last_known_affected_version_range": "<= 1.13.6"
          }
        },
        {
          "package": {
            "name": "golang.org/x/text",
            "ecosystem": "Go",
            "purl": "pkg:golang/golang.org/x/text"
          },
          "ranges": [
            {
              "type": "SEMVER",
              "events": [
                {
                  "introduced": "1.14.0"
                },
                {
                  "fixed": "1.14.2"
                }
              ]
            }
          ],
          "database_specific": {
            "source": "Source",
            "last_known_affected_version_range": "<= 1.14.1"
          }
        },
        {
          "package": {
            "name": "golang.org/x/text",
            "ecosystem": "Go",
            "purl": "pkg:golang/golang.org/x/text"
          },
          "ranges": [
            {
              "type": "SEMVER",
              "events": [
                {
                  "introduced": "0"
                },
                {
                  "fixed": "1.12.14"
                }
              ]
            }
          ],
          "database_specific": {
            "source": "Source",
            "last_known_affected_version_range": "<= 1.12.13"
          }
        }
      ],
      "schema_version": "1.6.0",
      "severity": []
    }
  ]
}
`

const nonSemver = `
{
  "vulns": [
    {
      "id": "GHSA-123",
      "summary": "Summary",
      "details": "Details",
      "aliases": [
        "CVE-2023-39347"
      ],
      "modified": "2023-09-27T15:42:11Z",
      "published": "2023-09-26T18:00:22Z",
      "database_specific": {},
      "references": [],
      "affected": [
        {
          "package": {
            "name": "golang.org/x/text",
            "ecosystem": "Go",
            "purl": "pkg:golang/golang.org/x/text"
          },
          "ranges": [
            {
              "type": "GIT",
              "events": [
                {
                  "introduced": "commitHash1"
                },
                {
                  "fixed": "commitHash2"
                }
              ]
            }
          ],
          "database_specific": {
            "source": "Source"
          }
        }
      ],
      "schema_version": "1.6.0",
      "severity": []
    }
  ]
}
`

const notFixed = `
{
  "vulns": [
    {
      "id": "GHSA-123",
      "summary": "Summary",
      "details": "Details",
      "aliases": [
        "CVE-2023-39347"
      ],
      "modified": "2023-09-27T15:42:11Z",
      "published": "2023-09-26T18:00:22Z",
      "database_specific": {},
      "references": [],
      "affected": [
        {
          "package": {
            "name": "golang.org/x/text",
            "ecosystem": "Go",
            "purl": "pkg:golang/golang.org/x/text"
          },
          "ranges": [
            {
              "type": "SEMVER",
              "events": [
                {
                  "introduced": "0"
                }
              ]
            }
          ],
          "database_specific": {
            "source": "Source"
          }
        }
      ],
      "schema_version": "1.6.0",
      "severity": []
    }
  ]
}
`

func TestGoVulnDb(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		mockVulnHandler http.HandlerFunc
		depName         string
		depVersion      string
		expectError     bool
		expectReply     *VulnerabilityResponse
	}{
		{
			name: "SemverMultipleRanges",
			mockVulnHandler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte(multipleRanges))
				if err != nil {
					t.Fatal(err)
				}
			},
			depName:    "golang.org/x/text",
			depVersion: "v1.13.1",
			expectReply: &VulnerabilityResponse{
				Vulns: []Vulnerability{
					{
						ID:         "GHSA-123",
						Summary:    "Summary",
						Details:    "Details",
						Introduced: "1.13.0",
						Fixed:      "1.13.7",
						Type:       "SEMVER",
					},
				},
			},
		},
		{
			name: "NonSemver",
			mockVulnHandler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte(nonSemver))
				if err != nil {
					t.Fatal(err)
				}
			},
			depName:    "golang.org/x/text",
			depVersion: "v1.13.1",
			expectReply: &VulnerabilityResponse{
				Vulns: []Vulnerability{
					{
						ID:         "GHSA-123",
						Summary:    "Summary",
						Details:    "Details",
						Introduced: "commitHash1",
						Fixed:      "commitHash2",
						Type:       "GIT",
					},
				},
			},
		},
		{
			name: "NotFixed",
			mockVulnHandler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte(notFixed))
				if err != nil {
					t.Fatal(err)
				}
			},
			depName:    "golang.org/x/text",
			depVersion: "v1.13.1",
			expectReply: &VulnerabilityResponse{
				Vulns: []Vulnerability{
					{
						ID:         "GHSA-123",
						Summary:    "Summary",
						Details:    "Details",
						Introduced: "0",
						Fixed:      "",
						Type:       "SEMVER",
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			vulnServer := httptest.NewServer(tt.mockVulnHandler)
			defer vulnServer.Close()

			db := newOsvDb(vulnServer.URL)
			assert.NotNil(t, db, "Failed to create OSV DB")

			dep := &pbinternal.Dependency{
				Name:    tt.depName,
				Version: tt.depVersion,
			}

			r, err := http.NewRequest("POST", vulnServer.URL, bytes.NewReader([]byte(`{}`)))
			require.NoError(t, err, "failed to create request")

			reply, err := db.SendRecvRequest(r, dep)
			if tt.expectError {
				assert.Error(t, err, "Expected error")
			} else {
				assert.NoError(t, err, "Expected no error")
				require.Equal(t, tt.expectReply, reply, "expected reply to match mock data")
			}
		})
	}
}

func TestOsvdb_NewQuery(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		depName             string
		depVersion          string
		eco                 pbinternal.DepEcosystem
		expectedPackageName string
	}{
		{
			name:                "Go",
			depName:             "golang.org/x/text",
			depVersion:          "v1.13.1",
			eco:                 pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
			expectedPackageName: "golang.org/x/text",
		},
		{
			name:                "NPM",
			depName:             "typescript",
			depVersion:          "5.5.4",
			eco:                 pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			expectedPackageName: "typescript",
		},
		{
			name:                "PyPI",
			depName:             "Django",
			depVersion:          "3.2.21",
			eco:                 pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
			expectedPackageName: "django",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()

			vulnServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			defer vulnServer.Close()

			db := newOsvDb(vulnServer.URL)
			assert.NotNil(t, db, "Failed to create OSV DB")

			dep := &pbinternal.Dependency{
				Name:    tt.depName,
				Version: tt.depVersion,
			}

			r, err := db.NewQuery(ctx, dep, tt.eco)

			assert.NoError(t, err, "Expected no error")

			bodyBytes, err := io.ReadAll(r.Body)
			require.NoError(t, err, "failed to read request body")

			var reqBody map[string]interface{}
			err = json.Unmarshal(bodyBytes, &reqBody)
			require.NoError(t, err, "failed to unmarshal request body")

			pkg, ok := reqBody["package"].(map[string]interface{})
			require.True(t, ok)

			// Verify that the package name is normalized to lowercase
			packageName, ok := pkg["name"].(string)
			require.True(t, ok)
			require.Equal(t, tt.expectedPackageName, packageName)
		})
	}
}

func TestOsvdb_ClientHardening(t *testing.T) {
	t.Parallel()

	db := newOsvDb("https://api.osv.dev/v1/query")
	require.NotNil(t, db.client)
	require.Equal(t, vulncheckHTTPTimeout, db.client.Timeout)

	t.Run("rejects oversized response body", func(t *testing.T) {
		t.Parallel()

		vulnServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"vulns":[],"pad":"` + strings.Repeat("a", maxVulncheckResponseSize+1) + `"}`))
		}))
		defer vulnServer.Close()

		testDB := newOsvDb(vulnServer.URL)
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, vulnServer.URL, bytes.NewReader([]byte(`{}`)))
		require.NoError(t, err)

		_, err = testDB.SendRecvRequest(req, &pbinternal.Dependency{Name: "pkg", Version: "1.0.0"})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds maximum size")
	})
}
