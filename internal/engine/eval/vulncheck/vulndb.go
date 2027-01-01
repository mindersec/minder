// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package vulncheck provides the vulnerability check evaluator
package vulncheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/go-version"

	pbinternal "github.com/mindersec/minder/internal/proto"
)

// Vulnerability is a vulnerability JSON representation
type Vulnerability struct {
	ID         string `json:"id"`
	Summary    string `json:"summary"`
	Details    string `json:"details"`
	Introduced string `json:"introduced,omitempty"`
	Fixed      string `json:"fixed,omitempty"`
	Type       string `json:"type"`
}

// VulnerabilityResponse is a response from the vulnerability database
type VulnerabilityResponse struct {
	Vulns []Vulnerability `json:"vulns"`
}

// TODO(jakub): it's ugly that we depend on types from ingester/diff
type vulnDb interface {
	NewQuery(ctx context.Context, dep *pbinternal.Dependency, eco pbinternal.DepEcosystem) (*http.Request, error)
	SendRecvRequest(r *http.Request, dep *pbinternal.Dependency) (*VulnerabilityResponse, error)
}

// OSVResponse is a response from the OSV database
type OSVResponse struct {
	Vulns []struct {
		ID               string    `json:"id"`
		Summary          string    `json:"summary"`
		Details          string    `json:"details"`
		Aliases          []string  `json:"aliases"`
		Modified         time.Time `json:"modified"`
		Published        time.Time `json:"published"`
		DatabaseSpecific struct {
			GithubReviewedAt string   `json:"github_reviewed_at"`
			GithubReviewed   bool     `json:"github_reviewed"`
			Severity         string   `json:"severity"`
			CweIDs           []string `json:"cwe_ids"`
			NvdPublishedAt   string   `json:"nvd_published_at"`
		} `json:"database_specific"`
		References []struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"references"`
		Affected []struct {
			Package struct {
				Name      string `json:"name"`
				Ecosystem string `json:"ecosystem"`
				Purl      string `json:"purl"`
			} `json:"package"`
			Ranges []struct {
				Type   string `json:"type"`
				Events []struct {
					Introduced   string `json:"introduced,omitempty"`
					Fixed        string `json:"fixed,omitempty"`
					LastAffected string `json:"last_affected,omitempty"`
				} `json:"events"`
			} `json:"ranges"`
			DatabaseSpecific struct {
				Source string `json:"source"`
			} `json:"database_specific"`
		} `json:"affected"`
		SchemaVersion string `json:"schema_version"`
		Severity      []struct {
			Type  string `json:"type"`
			Score string `json:"score"`
		} `json:"severity"`
	} `json:"vulns"`
}

type osvInterval struct {
	introduced   string
	fixed        string
	lastAffected string
}

func toVulnerabilityResponse(osvResp *OSVResponse, dep *pbinternal.Dependency) *VulnerabilityResponse {
	var vulnResp VulnerabilityResponse

	for _, osvVuln := range osvResp.Vulns {
		vuln := Vulnerability{
			ID:      osvVuln.ID,
			Summary: osvVuln.Summary,
			Details: osvVuln.Details,
		}

	affectedLoop:
		for _, affected := range osvVuln.Affected {
			for _, r := range affected.Ranges {
				var introduced string
				var fixed string
				if r.Type == "SEMVER" {
					intervals := semverIntervalsFromEvents(r.Events)
					for _, iv := range intervals {
						switch {
						case iv.introduced != "" && iv.fixed != "":
							if currentVersionInRange(dep.Version, iv.introduced, iv.fixed, false) {
								// we have found the fixed version with the smallest delta from the current version
								vuln.Type = r.Type
								vuln.Introduced = iv.introduced
								vuln.Fixed = iv.fixed
								break affectedLoop
							}
						case iv.introduced != "" && iv.lastAffected != "":
							if currentVersionInRange(dep.Version, iv.introduced, iv.lastAffected, true) {
								// last_affected is an inclusive upper bound with no fixed version in this interval.
								vuln.Type = r.Type
								vuln.Introduced = iv.introduced
								vuln.Fixed = ""
								break affectedLoop
							}
						case iv.introduced != "" && currentVersionAtOrAbove(dep.Version, iv.introduced):
							// Current version falls in an unfixed range; clear any earlier fallback fix and stop.
							vuln.Type = r.Type
							vuln.Introduced = iv.introduced
							vuln.Fixed = ""
							break affectedLoop
						}
					}
					if len(intervals) > 0 {
						last := intervals[len(intervals)-1]
						introduced = last.introduced
						fixed = last.fixed
					}
				} else {
					for _, event := range r.Events {
						if event.Introduced != "" {
							introduced = event.Introduced
						}
						if event.Fixed != "" {
							fixed = event.Fixed
						}
					}
				}

				// if we can't determine which range the current version belongs to, use any range,
				// but don't let a range without a fix overwrite an earlier range that has Fixed set.
				if fixed != "" || vuln.Fixed == "" {
					vuln.Type = r.Type
					if introduced != "" {
						vuln.Introduced = introduced
					}
					if fixed != "" {
						vuln.Fixed = fixed
					}
				}
			}
		}

		// Add to the result
		vulnResp.Vulns = append(vulnResp.Vulns, vuln)
	}
	return &vulnResp
}

func semverIntervalsFromEvents(events []struct {
	Introduced   string `json:"introduced,omitempty"`
	Fixed        string `json:"fixed,omitempty"`
	LastAffected string `json:"last_affected,omitempty"`
}) []osvInterval {
	type parsedEvent struct {
		introduced   string
		fixed        string
		lastAffected string
		ver          *version.Version
	}

	parsed := make([]parsedEvent, 0, len(events))
	allParsed := true
	for _, ev := range events {
		verStr := ev.Introduced
		if verStr == "" {
			verStr = ev.Fixed
		}
		if verStr == "" {
			verStr = ev.LastAffected
		}
		v, ok := parseNormalizedVersion(verStr)
		if !ok {
			allParsed = false
		}
		parsed = append(parsed, parsedEvent{
			introduced:   ev.Introduced,
			fixed:        ev.Fixed,
			lastAffected: ev.LastAffected,
			ver:          v,
		})
	}

	if allParsed {
		sort.SliceStable(parsed, func(i, j int) bool {
			cmp := parsed[i].ver.Compare(parsed[j].ver)
			if cmp != 0 {
				return cmp < 0
			}
			// Close an interval ending at this version before opening a new one at the same version.
			return (parsed[i].fixed != "" || parsed[i].lastAffected != "") && parsed[j].introduced != ""
		})
	}

	var intervals []osvInterval
	var curIntroduced string
	for _, ev := range parsed {
		if ev.introduced != "" {
			if curIntroduced != "" {
				intervals = append(intervals, osvInterval{introduced: curIntroduced})
			}
			curIntroduced = ev.introduced
		}
		if ev.fixed != "" {
			intervals = append(intervals, osvInterval{introduced: curIntroduced, fixed: ev.fixed})
			curIntroduced = ""
		}
		if ev.lastAffected != "" {
			intervals = append(intervals, osvInterval{introduced: curIntroduced, lastAffected: ev.lastAffected})
			curIntroduced = ""
		}
	}
	if curIntroduced != "" {
		intervals = append(intervals, osvInterval{introduced: curIntroduced})
	}
	return intervals
}

func parseNormalizedVersion(raw string) (*version.Version, bool) {
	if raw == "" {
		return nil, false
	}
	v, err := version.NewVersion(strings.TrimPrefix(raw, "v"))
	if err != nil {
		return nil, false
	}
	return v, true
}

func currentVersionInRange(currentVersion, introducedVersion, endVersion string, inclusiveEnd bool) bool {
	current, ok := parseNormalizedVersion(currentVersion)
	if !ok {
		return false
	}
	introduced, ok := parseNormalizedVersion(introducedVersion)
	if !ok {
		return false
	}
	end, ok := parseNormalizedVersion(endVersion)
	if !ok {
		return false
	}
	if !introduced.LessThanOrEqual(current) {
		return false
	}
	if inclusiveEnd {
		return current.LessThanOrEqual(end)
	}
	return end.GreaterThan(current)
}

func currentVersionAtOrAbove(currentVersion string, introducedVersion string) bool {
	current, ok := parseNormalizedVersion(currentVersion)
	if !ok {
		return false
	}
	introduced, ok := parseNormalizedVersion(introducedVersion)
	if !ok {
		return false
	}
	return introduced.LessThanOrEqual(current)
}

type osvdb struct {
	client   *http.Client
	endpoint string
}

func newOsvDb(endpoint string) *osvdb {
	return &osvdb{
		client:   &http.Client{},
		endpoint: endpoint,
	}
}

func (o *osvdb) NewQuery(ctx context.Context, dep *pbinternal.Dependency, eco pbinternal.DepEcosystem) (*http.Request, error) {
	var dependencyName string

	if eco == pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI {
		dependencyName = pyNormalizeName(dep.Name)
	} else {
		dependencyName = dep.Name
	}

	reqBody := map[string]interface{}{
		"version": dep.Version,
		"package": map[string]string{
			"name":      dependencyName,
			"ecosystem": eco.AsString(),
		},
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("could not marshal request body: %w", err)
	}

	req, err := http.NewRequest("POST", o.endpoint, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("could not create request: %w", err)
	}
	req = req.WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")

	return req, nil
}

func (o *osvdb) SendRecvRequest(r *http.Request, dep *pbinternal.Dependency) (*VulnerabilityResponse, error) {
	resp, err := o.client.Do(r)
	if err != nil {
		return nil, fmt.Errorf("could not send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	// TODO(jakub): use the JQ accessor isntead?
	var response OSVResponse
	err = json.NewDecoder(resp.Body).Decode(&response)
	if err != nil {
		return nil, fmt.Errorf("could not decode response body: %w", err)
	}

	return toVulnerabilityResponse(&response, dep), nil
}

// Normalize the package name for PyPI
// See https://packaging.python.org/en/latest/specifications/name-normalization/#name-normalization)
func pyNormalizeName(pkgName string) string {
	regex := regexp.MustCompile(`[-_.]+`)
	result := regex.ReplaceAllString(pkgName, "-")
	return strings.ToLower(result)
}
