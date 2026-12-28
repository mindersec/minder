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

const multiEcosystem = `
{
  "vulns": [
    {
      "id": "GHSA-m5vv-6r4h-3vj9",
      "summary": "Azure Identity elevation of privilege",
      "details": "Details",
      "affected": [
        {
          "package": {
            "name": "azure-identity",
            "ecosystem": "PyPI"
          },
          "ranges": [
            {
              "type": "ECOSYSTEM",
              "events": [
                {
                  "introduced": "0"
                },
                {
                  "fixed": "1.16.1"
                }
              ]
            }
          ]
        },
        {
          "package": {
            "name": "@azure/identity",
            "ecosystem": "npm"
          },
          "ranges": [
            {
              "type": "SEMVER",
              "events": [
                {
                  "introduced": "0"
                },
                {
                  "fixed": "4.2.1"
                }
              ]
            }
          ]
        },
        {
          "package": {
            "name": "github.com/Azure/azure-sdk-for-go/sdk/azidentity",
            "ecosystem": "Go"
          },
          "ranges": [
            {
              "type": "SEMVER",
              "events": [
                {
                  "introduced": "0"
                },
                {
                  "fixed": "1.6.0"
                }
              ]
            }
          ]
        }
      ]
    }
  ]
}
`

const sameEcosystemMultiplePackages = `
{
  "vulns": [
    {
      "id": "GHSA-jg74-mwgw-v6x3",
      "summary": "Multi-module Go advisory",
      "details": "Details",
      "affected": [
        {
          "package": {
            "name": "github.com/openbao/openbao",
            "ecosystem": "Go"
          },
          "ranges": [
            {
              "type": "SEMVER",
              "events": [
                {
                  "introduced": "0"
                },
                {
                  "fixed": "2.0.1"
                }
              ]
            }
          ]
        },
        {
          "package": {
            "name": "github.com/hashicorp/vault",
            "ecosystem": "Go"
          },
          "ranges": [
            {
              "type": "SEMVER",
              "events": [
                {
                  "introduced": "0"
                },
                {
                  "fixed": "1.20.1"
                }
              ]
            }
          ]
        }
      ]
    }
  ]
}
`

const sameNameDifferentEcosystems = `
{
  "vulns": [
    {
      "id": "GHSA-same-name",
      "summary": "Same name across ecosystems",
      "details": "Details",
      "affected": [
        {
          "package": {
            "name": "shared-pkg",
            "ecosystem": "npm"
          },
          "ranges": [
            {
              "type": "SEMVER",
              "events": [
                {
                  "introduced": "0"
                },
                {
                  "fixed": "3.0.0"
                }
              ]
            }
          ]
        },
        {
          "package": {
            "name": "shared-pkg",
            "ecosystem": "PyPI"
          },
          "ranges": [
            {
              "type": "ECOSYSTEM",
              "events": [
                {
                  "introduced": "0"
                },
                {
                  "fixed": "1.2.0"
                }
              ]
            }
          ]
        }
      ]
    }
  ]
}
`

const bareGitRangeNoPackage = `
{
  "vulns": [
    {
      "id": "CVE-2024-0001",
      "summary": "Bare GIT range",
      "details": "Details",
      "affected": [
        {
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
          ]
        }
      ]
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
		depEcosystem    pbinternal.DepEcosystem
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
		{
			name: "MultiEcosystemAdvisoryMatchesGoPackage",
			mockVulnHandler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte(multiEcosystem))
				if err != nil {
					t.Fatal(err)
				}
			},
			depName:      "github.com/Azure/azure-sdk-for-go/sdk/azidentity",
			depVersion:   "v1.5.0",
			depEcosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
			expectReply: &VulnerabilityResponse{
				Vulns: []Vulnerability{
					{
						ID:         "GHSA-m5vv-6r4h-3vj9",
						Summary:    "Azure Identity elevation of privilege",
						Details:    "Details",
						Introduced: "0",
						Fixed:      "1.6.0",
						Type:       "SEMVER",
					},
				},
			},
		},
		{
			name: "MultiEcosystemAdvisoryMatchesNormalizedPyPIPackage",
			mockVulnHandler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte(multiEcosystem))
				if err != nil {
					t.Fatal(err)
				}
			},
			depName:      "Azure_Identity",
			depVersion:   "1.15.0",
			depEcosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
			expectReply: &VulnerabilityResponse{
				Vulns: []Vulnerability{
					{
						ID:         "GHSA-m5vv-6r4h-3vj9",
						Summary:    "Azure Identity elevation of privilege",
						Details:    "Details",
						Introduced: "0",
						Fixed:      "1.16.1",
						Type:       "ECOSYSTEM",
					},
				},
			},
		},
		{
			name: "SameEcosystemAdvisoryWithTwoPackages",
			mockVulnHandler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte(sameEcosystemMultiplePackages))
				if err != nil {
					t.Fatal(err)
				}
			},
			depName:      "github.com/hashicorp/vault",
			depVersion:   "v1.10.0",
			depEcosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
			expectReply: &VulnerabilityResponse{
				Vulns: []Vulnerability{
					{
						ID:         "GHSA-jg74-mwgw-v6x3",
						Summary:    "Multi-module Go advisory",
						Details:    "Details",
						Introduced: "0",
						Fixed:      "1.20.1",
						Type:       "SEMVER",
					},
				},
			},
		},
		{
			name: "SameNameDifferentEcosystems",
			mockVulnHandler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte(sameNameDifferentEcosystems))
				if err != nil {
					t.Fatal(err)
				}
			},
			depName:      "shared-pkg",
			depVersion:   "1.0.0",
			depEcosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
			expectReply: &VulnerabilityResponse{
				Vulns: []Vulnerability{
					{
						ID:         "GHSA-same-name",
						Summary:    "Same name across ecosystems",
						Details:    "Details",
						Introduced: "0",
						Fixed:      "1.2.0",
						Type:       "ECOSYSTEM",
					},
				},
			},
		},
		{
			name: "BareGitRangeWithoutPackageRemainsPermissive",
			mockVulnHandler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte(bareGitRangeNoPackage))
				if err != nil {
					t.Fatal(err)
				}
			},
			depName:      "github.com/hashicorp/vault",
			depVersion:   "v1.10.0",
			depEcosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
			expectReply: &VulnerabilityResponse{
				Vulns: []Vulnerability{
					{
						ID:         "CVE-2024-0001",
						Summary:    "Bare GIT range",
						Details:    "Details",
						Introduced: "commitHash1",
						Fixed:      "commitHash2",
						Type:       "GIT",
					},
				},
			},
		},
		{
			name: "NoMatchingAffectedEntryLeavesFixEmpty",
			mockVulnHandler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, err := w.Write([]byte(sameEcosystemMultiplePackages))
				if err != nil {
					t.Fatal(err)
				}
			},
			depName:      "github.com/example/other",
			depVersion:   "v1.0.0",
			depEcosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
			expectReply: &VulnerabilityResponse{
				Vulns: []Vulnerability{
					{
						ID:      "GHSA-jg74-mwgw-v6x3",
						Summary: "Multi-module Go advisory",
						Details: "Details",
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
			db.client = vulnServer.Client()
			assert.NotNil(t, db, "Failed to create OSV DB")

			dep := &pbinternal.Dependency{
				Ecosystem: tt.depEcosystem,
				Name:      tt.depName,
				Version:   tt.depVersion,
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
