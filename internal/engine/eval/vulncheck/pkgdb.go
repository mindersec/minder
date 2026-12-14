// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package vulncheck provides the vulnerability check evaluator
package vulncheck

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"deps.dev/util/semver"
	"github.com/puzpuzpuz/xsync/v3"
	"golang.org/x/mod/module"

	pbinternal "github.com/mindersec/minder/internal/proto"
	"github.com/mindersec/minder/internal/util"
)

// ErrPkgNotFound is returned when the package is not found in the package repository
var ErrPkgNotFound = fmt.Errorf("package not found")

func urlFromEndpointAndPaths(
	endpoint string,
	pathComponents ...string,
) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to parse endpoint: %w", err)
	}
	u = u.JoinPath(pathComponents...)

	return u, nil
}

type formatterMeta struct {
	pkgRegistryLookupError error
}

// The patchLocatorFormatter interface is used to format the patch suggestion
// for the particular package manager. The interface should probably be refactored
// and each type implementing its own interface should handle the indenting rather
// than the review handler.
type patchLocatorFormatter interface {
	LineHasDependency(line string) bool
	IndentedString(indent int, oldDepLine string, oldDep *pbinternal.Dependency) string
	HasPatchedVersion() bool
	GetPatchedVersion() string
	GetFormatterMeta() formatterMeta
}

// RepoQuerier is the interface for querying a repository
type RepoQuerier interface {
	SendRecvRequest(ctx context.Context, dep *pbinternal.Dependency, patched string, latest bool) (patchLocatorFormatter, error)
	NoPatchAvailableFormatter(dep *pbinternal.Dependency) patchLocatorFormatter
	PkgRegistryErrorFormatter(dep *pbinternal.Dependency, registryErr error) patchLocatorFormatter
}

type repoCache struct {
	cache *xsync.MapOf[string, RepoQuerier]
}

func newRepoCache() *repoCache {
	return &repoCache{
		cache: xsync.NewMapOf[string, RepoQuerier](),
	}
}

func (rc *repoCache) newRepository(ecoConfig *ecosystemConfig) (RepoQuerier, error) {
	if repo, exists := rc.cache.Load(ecoConfig.Name); exists {
		return repo, nil
	}

	var repo RepoQuerier
	switch ecoConfig.Name {
	case "npm":
		repo = newNpmRepository(ecoConfig.PackageRepository.Url)
	case "go":
		repo = newGoProxySumRepository(ecoConfig.PackageRepository.Url, ecoConfig.SumRepository.Url)
	case "pypi":
		repo = newPyPIRepository(ecoConfig.PackageRepository.Url)
	default:
		return nil, fmt.Errorf("unknown ecosystem: %s", ecoConfig.Name)
	}

	rc.cache.Store(ecoConfig.Name, repo)
	return repo, nil
}

type packageJson struct {
	formatterMeta

	Name    string `json:"name"`
	Version string `json:"version"`
	Dist    struct {
		Integrity string `json:"integrity"`
		Tarball   string `json:"tarball"`
	} `json:"dist"`
}

// IndentedString returns the "version", "resolved" and "integrity" lines of
// the package's package-lock.json entry. The review comment starts at the
// entry's "version" line, so the package path line isn't part of the
// suggestion; indent is the indentation of that package path line.
func (pj *packageJson) IndentedString(indent int, _ string, _ *pbinternal.Dependency) string {
	padding := fmt.Sprintf("%*s", indent, "")
	innerPadding := padding + "  " // Add 2 extra spaces

	// format each line with leadingWhitespace and 2 extra spaces
	data := innerPadding + fmt.Sprintf("\"version\": \"%s\",\n", pj.Version)
	data += innerPadding + fmt.Sprintf("\"resolved\": \"%s\",\n", pj.Dist.Tarball)
	data += innerPadding + fmt.Sprintf("\"integrity\": \"%s\",", pj.Dist.Integrity)

	return data
}

func (pj *packageJson) LineHasDependency(versionPack string) bool {
	// In npmVersionPack we are searching for the following:
	// 0: the current file line (presumably the npm package name)
	// 1: the version of the npm package
	// 2: the version line that we are looking for
	npmVersionPack := strings.Split(versionPack, "\n")
	if npmVersionPack == nil || len(npmVersionPack) != 3 {
		return false
	}

	pkgLine := fmt.Sprintf(`/%s": {`, pj.Name)
	return strings.Contains(npmVersionPack[0], pkgLine) && strings.Contains(npmVersionPack[1], npmVersionPack[2])
}

func (pj *packageJson) HasPatchedVersion() bool {
	return pj.Version != ""
}

func (pj *packageJson) GetPatchedVersion() string {
	return pj.Version
}

func (pj *packageJson) GetFormatterMeta() formatterMeta {
	if pj == nil {
		return formatterMeta{}
	}
	return pj.formatterMeta
}

// check that pypi repository implements RepoQuerier
var _ RepoQuerier = (*pypiRepository)(nil)

type pypiRepository struct {
	client   *http.Client
	endpoint string
}

// PyPiReply is the reply from the PyPi API
type PyPiReply struct {
	formatterMeta

	Info struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"info"`
}

// IndentedString returns the patch suggestion for a requirement.txt file
// This method satisfies the patchLocatorFormatter interface where different
// package managers have different patch formats and different ways of presenting
// them. Since PyPi doesn't indent, but can specify zero or multiple versions, we
// don't care about the indent parameter. This is ripe for refactoring, though,
// see the comment in the patchLocatorFormatter interface.
func (p *PyPiReply) IndentedString(_ int, oldDepLine string, oldDep *pbinternal.Dependency) string {
	// Replace the version at its specifier, not its first occurrence in the
	// line: that can be part of the package name ("py2neo==2") or an
	// exclusion ("pkg!=2.0,>=2.0").
	// Like the parser, don't look past an inline comment.
	spec, _, _ := strings.Cut(oldDepLine, "#")
	start, end := -1, -1
	for _, m := range util.PyRequestsVersionRegexp.FindAllStringSubmatchIndex(spec, -1) {
		// m[2:4] is the operator, m[4:6] the version
		if oldDepLine[m[4]:m[5]] != oldDep.Version {
			continue
		}
		op := oldDepLine[m[2]:m[3]]
		upperOrExclusion := op == "<" || op == "<=" || op == "!="
		if start == -1 || !upperOrExclusion {
			start, end = m[4], m[5]
		}
		if !upperOrExclusion {
			break
		}
	}
	if start != -1 {
		oldDepLine = oldDepLine[:start] + p.Info.Version + oldDepLine[end:]
	}
	return pyReqAllowVersion(oldDepLine, p.Info.Version)
}

// pyReqAllowVersion replaces the line's specifiers with ">=version" if they
// rule that version out. Updating the number alone can do that: "!=2.0" and
// "<2.0" would exclude the patched version, and ">=1.0,<2.0" would become a
// range nothing satisfies. Specifiers that can't be parsed are left alone.
func pyReqAllowVersion(line, version string) string {
	spec, _, _ := strings.Cut(line, "#")
	first := util.PyRequestsVersionRegexp.FindStringSubmatchIndex(spec)
	if first == nil {
		return line
	}
	// The specifiers run from the first operator up to whatever follows them:
	// a closing parenthesis, an environment marker, a pip option or a line
	// continuation.
	start, end := first[2], len(spec)
	for _, stop := range []string{";", "--", `\`, ")"} {
		if i := strings.Index(spec[start:end], stop); i != -1 {
			end = start + i
		}
	}
	end = start + len(strings.TrimRight(spec[start:end], " \t\r"))

	constraint, err := semver.PyPI.ParseConstraint(spec[start:end])
	if err != nil || constraint.Match(version) {
		return line
	}
	return line[:start] + ">=" + version + line[end:]
}

// LineHasDependency returns true if the requirement.txt line is for the same package as the receiver
func (p *PyPiReply) LineHasDependency(line string) bool {
	name, ok := util.PyRequestsName(line)
	if !ok {
		return false
	}
	return pyNormalizeName(name) == pyNormalizeName(p.Info.Name)
}

// HasPatchedVersion returns true if the vulnerable package can be updated to a patched version
func (p *PyPiReply) HasPatchedVersion() bool {
	return p.Info.Version != ""
}

// GetPatchedVersion returns the suggested patch version for a vulnerable package
func (p *PyPiReply) GetPatchedVersion() string {
	return p.Info.Version
}

// GetFormatterMeta returns the formatterMeta for the PyPiReply
func (p *PyPiReply) GetFormatterMeta() formatterMeta {
	if p == nil {
		return formatterMeta{}
	}
	return p.formatterMeta
}

func (p *pypiRepository) SendRecvRequest(ctx context.Context, dep *pbinternal.Dependency, patched string, latest bool,
) (patchLocatorFormatter, error) {
	req, err := p.newRequest(ctx, dep, patched, latest)
	if err != nil {
		return nil, fmt.Errorf("could not create request: %w", err)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrPkgNotFound
	} else if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("received non-200 response: %d", resp.StatusCode)
	}

	var pkgJson PyPiReply
	dec := json.NewDecoder(resp.Body)
	if err := dec.Decode(&pkgJson); err != nil {
		return nil, fmt.Errorf("could not unmarshal response: %w", err)
	}

	return &pkgJson, nil
}

func (*pypiRepository) NoPatchAvailableFormatter(dep *pbinternal.Dependency) patchLocatorFormatter {
	return &PyPiReply{
		Info: struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}{Name: dep.Name, Version: ""},
	}
}

func (*pypiRepository) PkgRegistryErrorFormatter(dep *pbinternal.Dependency, registryErr error) patchLocatorFormatter {
	return &PyPiReply{
		formatterMeta: formatterMeta{
			pkgRegistryLookupError: registryErr,
		},
		Info: struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}{Name: dep.Name, Version: ""},
	}
}

func newPyPIRepository(endpoint string) *pypiRepository {
	return &pypiRepository{
		client:   &http.Client{},
		endpoint: endpoint,
	}
}

func (p *pypiRepository) newRequest(
	ctx context.Context, dep *pbinternal.Dependency, patched string, latest bool,
) (*http.Request, error) {
	var u *url.URL
	var err error

	if latest {
		u, err = urlFromEndpointAndPaths(p.endpoint, dep.Name, "json")
	} else {
		u, err = urlFromEndpointAndPaths(p.endpoint, dep.Name, patched, "json")
	}

	if err != nil {
		return nil, fmt.Errorf("could not parse endpoint: %w", err)
	}

	req, err := http.NewRequest("GET", u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("could not create request: %w", err)
	}
	req = req.WithContext(ctx)
	return req, nil
}

type npmRepository struct {
	client   *http.Client
	endpoint string
}

func newNpmRepository(endpoint string) *npmRepository {
	return &npmRepository{
		client:   &http.Client{},
		endpoint: endpoint,
	}
}

// check that npmRepository implements RepoQuerier
var _ RepoQuerier = (*npmRepository)(nil)

func (n *npmRepository) newRequest(
	ctx context.Context, dep *pbinternal.Dependency, patched string, latest bool,
) (*http.Request, error) {
	var version string
	if latest {
		version = "latest"
	} else {
		version = patched
	}
	u, err := urlFromEndpointAndPaths(n.endpoint, dep.Name, version)
	if err != nil {
		return nil, fmt.Errorf("could not parse endpoint: %w", err)
	}

	req, err := http.NewRequest("GET", u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("could not create request: %w", err)
	}
	req = req.WithContext(ctx)
	return req, nil
}

func (n *npmRepository) SendRecvRequest(ctx context.Context, dep *pbinternal.Dependency, patched string, latest bool,
) (patchLocatorFormatter, error) {
	req, err := n.newRequest(ctx, dep, patched, latest)
	if err != nil {
		return nil, fmt.Errorf("could not create request: %w", err)
	}

	resp, err := n.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrPkgNotFound
	} else if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("received non-200 response: %d", resp.StatusCode)
	}

	var pkgJson packageJson
	dec := json.NewDecoder(resp.Body)
	if err := dec.Decode(&pkgJson); err != nil {
		return nil, fmt.Errorf("could not unmarshal response: %w", err)
	}

	return &pkgJson, nil
}

func (*npmRepository) NoPatchAvailableFormatter(dep *pbinternal.Dependency) patchLocatorFormatter {
	return &packageJson{
		Name:    dep.Name,
		Version: "",
	}
}

func (*npmRepository) PkgRegistryErrorFormatter(dep *pbinternal.Dependency, registryErr error) patchLocatorFormatter {
	return &packageJson{
		formatterMeta: formatterMeta{
			pkgRegistryLookupError: registryErr,
		},
		Name:    dep.Name,
		Version: "",
	}
}

type goModPackage struct {
	formatterMeta

	// just for locating in the patch
	oldVersion string
	// lineRegexp caches goModLineRegexp, which LineHasDependency calls for
	// every line of the go.mod being searched.
	lineRegexp *regexp.Regexp

	Name           string `json:"name"`
	Version        string `json:"version"`
	ModuleHash     string `json:"module_hash"`
	DependencyHash string `json:"dependency_hash"`
}

// IndentedString returns the go.mod line with the version replaced by the
// patched one. Only the version is changed, so a "require" keyword, the
// line's indentation and any comment are kept. Without a line to edit it
// returns "<name> <version>", indented by indent spaces.
func (gmp *goModPackage) IndentedString(indent int, oldDepLine string, _ *pbinternal.Dependency) string {
	if m := gmp.goModLineRegexp().FindStringSubmatchIndex(oldDepLine); m != nil {
		// m[2]:m[3] is everything before the version, m[4]:m[5] the version
		return oldDepLine[:m[3]] + gmp.Version + oldDepLine[m[5]:]
	}
	return fmt.Sprintf("%s%s %s", strings.Repeat(" ", indent), gmp.Name, gmp.Version)
}

// LineHasDependency returns true if the go.mod line requires the module at the
// version being patched: "require <module> <version>", or "<module> <version>"
// in a require block. Other modules whose path starts with the same text, other
// versions and replace directives don't match.
func (gmp *goModPackage) LineHasDependency(line string) bool {
	return gmp.goModLineRegexp().MatchString(line)
}

// goModLineRegexp matches a go.mod line that requires the module at its old
// version. Its first group is the text before the version, its second the
// version. It is compiled on first use.
func (gmp *goModPackage) goModLineRegexp() *regexp.Regexp {
	if gmp.lineRegexp == nil {
		gmp.lineRegexp = regexp.MustCompile(`^(\s*(?:require\s+)?` + regexp.QuoteMeta(gmp.Name) + `\s+)(` +
			regexp.QuoteMeta(gmp.oldVersion) + `)(?:\s*$|\s+//)`)
	}
	return gmp.lineRegexp
}

func (gmp *goModPackage) HasPatchedVersion() bool {
	return gmp.Version != ""
}

func (gmp *goModPackage) GetPatchedVersion() string {
	return gmp.Version
}

func (gmp *goModPackage) GetFormatterMeta() formatterMeta {
	if gmp == nil {
		return formatterMeta{}
	}
	return gmp.formatterMeta
}

type goProxyRepository struct {
	proxyClient   *http.Client
	sumClient     *http.Client
	proxyEndpoint string
	sumEndpoint   string
}

func newGoProxySumRepository(proxyEndpoint, sumEndpoint string) *goProxyRepository {
	return &goProxyRepository{
		proxyClient:   &http.Client{},
		sumClient:     &http.Client{},
		proxyEndpoint: proxyEndpoint,
		sumEndpoint:   sumEndpoint,
	}
}

// check that npmRepository implements RepoQuerier
var _ RepoQuerier = (*goProxyRepository)(nil)

func (r *goProxyRepository) goProxyRequest(ctx context.Context, dep *pbinternal.Dependency, patched string, latest bool,
) (*http.Request, error) {
	var u *url.URL
	var err error

	// The module proxy protocol escapes upper-case letters in module paths and
	// versions ("github.com/BurntSushi/toml" is "github.com/!burnt!sushi/toml"),
	// and the proxy answers 404 for the unescaped path.
	modulePath := escapeModulePath(dep.Name)

	if latest {
		u, err = urlFromEndpointAndPaths(r.proxyEndpoint, modulePath, "@latest")
	} else {
		var version string
		if !strings.HasPrefix(patched, "v") {
			version = "v" + patched
		} else {
			version = patched
		}
		u, err = urlFromEndpointAndPaths(r.proxyEndpoint, modulePath, "@v", escapeModuleVersion(version)+".info")
	}

	if err != nil {
		return nil, fmt.Errorf("could not parse endpoint: %w", err)
	}

	req, err := http.NewRequest("GET", u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("could not create request: %w", err)
	}
	req = req.WithContext(ctx)
	return req, nil
}

// escapeModulePath escapes a module path for the module proxy and checksum
// database protocols, which encode each upper-case letter as "!" followed by
// its lower-case form ("github.com/BurntSushi/toml" is
// "github.com/!burnt!sushi/toml"); both answer 404 or 400 for the unescaped
// path. A string that isn't a valid module path is returned unchanged.
func escapeModulePath(path string) string {
	if escaped, err := module.EscapePath(path); err == nil {
		return escaped
	}
	return path
}

// escapeModuleVersion is escapeModulePath for a module version.
func escapeModuleVersion(version string) string {
	if escaped, err := module.EscapeVersion(version); err == nil {
		return escaped
	}
	return version
}

func (r *goProxyRepository) goSumRequest(ctx context.Context, depName, depVersion string) (*http.Request, error) {
	// The checksum database escapes module paths and versions the same way as
	// the module proxy.
	u, err := urlFromEndpointAndPaths(r.sumEndpoint,
		"lookup",
		fmt.Sprintf("%s@%s", escapeModulePath(depName), escapeModuleVersion(depVersion)))
	if err != nil {
		return nil, fmt.Errorf("could not parse endpoint: %w", err)
	}

	req, err := http.NewRequest("GET", u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("could not create request: %w", err)
	}
	req = req.WithContext(ctx)
	return req, nil
}

func parseGoSumReply(goPkg *goModPackage, reply io.Reader) error {
	lines := []string{}

	scanner := bufio.NewScanner(reply)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
		if len(lines) == 3 {
			break
		}
	}

	if err := scanner.Err(); err != nil {
		return fmt.Errorf("failed to read go.sum reply: %w", err)
	}
	if len(lines) < 3 {
		return fmt.Errorf("unexpected format for go.sum reply: expected at least 3 lines, got %d", len(lines))
	}

	parts := strings.Split(lines[1], " ")
	if len(parts) != 3 {
		return fmt.Errorf("unexpected format for go.mod checksum line")
	}
	if parts[0] != goPkg.Name {
		return fmt.Errorf("go.mod checksum line does not match dependency name (got %s, expected %s)", parts[0], goPkg.Name)
	}
	if parts[1] != goPkg.Version {
		return fmt.Errorf("go.mod checksum line does not match dependency version (got %s, expected %s)", parts[1], goPkg.Version)
	}
	goPkg.ModuleHash = parts[2]

	parts = strings.Split(lines[2], " ")
	if len(parts) != 3 {
		return fmt.Errorf("unexpected format for go.mod checksum line")
	}
	goPkg.DependencyHash = parts[2]

	return nil
}

func (r *goProxyRepository) SendRecvRequest(ctx context.Context, dep *pbinternal.Dependency, patched string, latest bool,
) (patchLocatorFormatter, error) {
	proxyReq, err := r.goProxyRequest(ctx, dep, patched, latest)
	if err != nil {
		return nil, fmt.Errorf("could not create pkg db request: %w", err)
	}

	proxyResp, err := r.proxyClient.Do(proxyReq)
	if err != nil {
		return nil, fmt.Errorf("could not send request: %w", err)
	}
	defer proxyResp.Body.Close()

	if proxyResp.StatusCode == http.StatusNotFound {
		return nil, ErrPkgNotFound
	} else if proxyResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("received non-200 response: %d", proxyResp.StatusCode)
	}

	goPackage := &goModPackage{
		Name:       dep.Name,
		oldVersion: dep.Version,
	}
	dec := json.NewDecoder(proxyResp.Body)
	if err := dec.Decode(&goPackage); err != nil {
		return nil, fmt.Errorf("could not unmarshal response: %w", err)
	}

	if goPackage.Version == "" {
		return nil, fmt.Errorf("could not find patched version for %s", dep.Name)
	}

	sumReq, err := r.goSumRequest(ctx, goPackage.Name, goPackage.Version)
	if err != nil {
		return nil, fmt.Errorf("could not create sum db request: %w", err)
	}

	sumResp, err := r.sumClient.Do(sumReq)
	if err != nil {
		return nil, fmt.Errorf("could not send request: %w", err)
	}
	defer sumResp.Body.Close()

	if sumResp.StatusCode == http.StatusNotFound {
		return nil, ErrPkgNotFound
	} else if sumResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("received non-200 response: %d", sumResp.StatusCode)
	}

	if err := parseGoSumReply(goPackage, sumResp.Body); err != nil {
		return nil, fmt.Errorf("could not parse go.sum reply: %w", err)
	}

	return goPackage, nil
}

func (*goProxyRepository) NoPatchAvailableFormatter(dep *pbinternal.Dependency) patchLocatorFormatter {
	return &goModPackage{
		Name:       dep.Name,
		oldVersion: dep.Version,
	}
}

func (*goProxyRepository) PkgRegistryErrorFormatter(dep *pbinternal.Dependency, registryErr error) patchLocatorFormatter {
	return &goModPackage{
		formatterMeta: formatterMeta{
			pkgRegistryLookupError: registryErr,
		},
		Name:       dep.Name,
		oldVersion: dep.Version,
	}
}
