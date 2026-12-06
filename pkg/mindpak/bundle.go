// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package mindpak abstracts to bundle profiles and rule types together in
// an artifact that allows for easy distribution and upgrade.
package mindpak

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/afero"
)

var (
	// ValidNameRegex is used to check a bundle name or namespace
	ValidNameRegex = regexp.MustCompile(`^[a-zA-Z0-9](?:[-_a-zA-Z0-9]{0,61}[a-zA-Z0-9])?$`)
)

// Bundle abstracts the bundle data.
//
// The bundle has a manifest. The manifest is composed by reading the
// Source filesystem and categorizing its entries.
type Bundle struct {
	Manifest *Manifest
	Metadata *Metadata
	Files    *Files
	Source   fs.StatFS
}

// NewBundleFromDirectory reads a directory from a directory and returns
// a bundle loaded with its contents. The bundle will have its Source filesystem
// bound to the directory via an os.DirFS.
func NewBundleFromDirectory(path string) (*Bundle, error) {
	i, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("opening bundle directory: %w", err)
	}
	if !i.IsDir() {
		return nil, fmt.Errorf("specified path is not a directory")
	}

	bundle := &Bundle{
		Source: os.DirFS(path).(fs.StatFS),
	}
	if err := bundle.ReadSource(); err != nil {
		return nil, fmt.Errorf("reading bundle data from %q: %w", path, err)
	}

	return bundle, nil
}

// NewBundleFromTarGZ loads a bundle from a .tar.gz file containing the bundle
// structure. Note that this implementation loads the entire contents of the
// bundle into memory.
// This is tested by the test in the `internal/marketplace` package.
func NewBundleFromTarGZ(path string) (*Bundle, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("error while opening %s: %w", path, err)
	}
	defer file.Close()

	gz, err := gzip.NewReader(file)
	if err != nil {
		return nil, fmt.Errorf("error while creating gzip reader for %s: %w", path, err)
	}
	defer gz.Close()

	tarReader := tar.NewReader(gz)
	sourceFS, err := copyTarIntoMemory(tarReader)
	if err != nil {
		return nil, err
	}

	bundle := &Bundle{
		Source: sourceFS,
	}
	if err := bundle.ReadSource(); err != nil {
		return nil, fmt.Errorf("reading bundle data from %q: %w", path, err)
	}

	return bundle, nil
}

// UpdateManifest updates the bundle manifest to reflect the bundle data source
func (b *Bundle) UpdateManifest() error {
	b.Manifest = &Manifest{
		Metadata: b.Metadata,
		Files:    b.Files,
	}
	return nil
}

// ReadSource loads the data from the mindpak source filesystem
func (b *Bundle) ReadSource() error {
	if b.Source == nil {
		return fmt.Errorf("unable to read source, mindpak filesystem not defined")
	}

	b.Manifest = &Manifest{
		Metadata: &Metadata{},
		Files: &Files{
			Profiles:    []*File{},
			RuleTypes:   []*File{},
			DataSources: []*File{},
		},
	}

	b.Files = &Files{
		Profiles:    []*File{},
		RuleTypes:   []*File{},
		DataSources: []*File{},
	}

	err := fs.WalkDir(b.Source, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("reading %q: %w", path, err)
		}
		if d.IsDir() {
			return nil
		}

		if !pathInKnownDirectory(path) {
			return fmt.Errorf("found unexpected entry in mindpak source: %q", path)
		}

		f, err := b.Source.Open(path)
		if err != nil {
			return fmt.Errorf("opening %q", path)
		}
		defer f.Close()

		if path == ManifestFileName {
			man := &Manifest{}
			if err := man.Read(f); err != nil {
				return fmt.Errorf("parsing manifest: %w", err)
			}
			b.Manifest = man
		}

		h := sha256.New()

		if _, err := io.Copy(h, f); err != nil {
			return fmt.Errorf("hashing %q", path)
		}

		fentry := File{
			Name: d.Name(),
			Hashes: map[HashAlgorithm]string{
				SHA256: fmt.Sprintf("%x", h.Sum(nil)),
			},
		}

		switch {
		case strings.HasPrefix(path, PathProfiles):
			b.Files.Profiles = append(b.Files.Profiles, &fentry)
		case strings.HasPrefix(path, PathRuleTypes):
			b.Files.RuleTypes = append(b.Files.RuleTypes, &fentry)
		case strings.HasPrefix(path, PathDataSources):
			b.Files.DataSources = append(b.Files.DataSources, &fentry)
		}

		return nil
	})

	if err != nil {
		return fmt.Errorf("traversing bundle: %w", err)
	}
	return nil
}

func pathInKnownDirectory(path string) bool {
	return strings.HasPrefix(path, PathProfiles+"/") ||
		strings.HasPrefix(path, PathRuleTypes+"/") ||
		strings.HasPrefix(path, PathDataSources+"/") ||
		strings.HasPrefix(path, ManifestFileName)
}

// Verify checks the contents of the bundle against its manifest.
//
// Every file declared in the manifest must be present in the bundle, every
// file in the bundle must be declared in the manifest, and the SHA-256 hash
// of each file must match the value recorded in the manifest. Bundles that do
// not declare any files, or that use an unsupported hash algorithm, are
// rejected.
func (b *Bundle) Verify() error {
	if b == nil {
		return fmt.Errorf("bundle is nil")
	}
	if b.Manifest == nil {
		return fmt.Errorf("bundle manifest is missing")
	}
	if b.Files == nil {
		return fmt.Errorf("bundle contents have not been loaded")
	}
	if b.Manifest.Files == nil {
		return fmt.Errorf("bundle manifest does not declare any files")
	}

	declaredFiles := len(b.Manifest.Files.Profiles) +
		len(b.Manifest.Files.RuleTypes) +
		len(b.Manifest.Files.DataSources)
	if declaredFiles == 0 {
		return fmt.Errorf("bundle manifest does not declare any files")
	}

	for _, group := range []struct {
		category string
		declared []*File
		actual   []*File
	}{
		{PathProfiles, b.Manifest.Files.Profiles, b.Files.Profiles},
		{PathRuleTypes, b.Manifest.Files.RuleTypes, b.Files.RuleTypes},
		{PathDataSources, b.Manifest.Files.DataSources, b.Files.DataSources},
	} {
		if err := verifyFiles(group.category, group.declared, group.actual); err != nil {
			return err
		}
	}

	return nil
}

func verifyFiles(category string, declared, actual []*File) error {
	actualByName := make(map[string]*File, len(actual))
	for _, f := range actual {
		if f == nil || f.Name == "" {
			return fmt.Errorf("%s: bundle contains a file with an empty name", category)
		}
		if _, ok := actualByName[f.Name]; ok {
			return fmt.Errorf("%s: bundle contains duplicate file %q", category, f.Name)
		}
		actualByName[f.Name] = f
	}

	declaredByName := make(map[string]struct{}, len(declared))
	for _, want := range declared {
		if want == nil || want.Name == "" {
			return fmt.Errorf("%s: manifest declares a file with an empty name", category)
		}
		if _, ok := declaredByName[want.Name]; ok {
			return fmt.Errorf("%s: manifest declares file %q more than once", category, want.Name)
		}
		declaredByName[want.Name] = struct{}{}

		got, ok := actualByName[want.Name]
		if !ok {
			return fmt.Errorf("%s: file %q is declared in the manifest but missing from the bundle", category, want.Name)
		}
		if err := verifyFileHashes(category, want, got); err != nil {
			return err
		}
	}

	for _, f := range actual {
		if _, ok := declaredByName[f.Name]; !ok {
			return fmt.Errorf("%s: file %q is present in the bundle but not declared in the manifest", category, f.Name)
		}
	}

	return nil
}

func verifyFileHashes(category string, want, got *File) error {
	if len(want.Hashes) == 0 {
		return fmt.Errorf("%s: file %q has no hashes in the manifest", category, want.Name)
	}

	for algo, wantHash := range want.Hashes {
		if algo != SHA256 {
			return fmt.Errorf("%s: file %q uses unsupported hash algorithm %q", category, want.Name, algo)
		}
		if wantHash == "" {
			return fmt.Errorf("%s: file %q has an empty %q hash in the manifest", category, want.Name, algo)
		}

		gotHash, ok := got.Hashes[algo]
		if !ok {
			return fmt.Errorf("%s: file %q has no %q hash in the bundle", category, want.Name, algo)
		}
		if !strings.EqualFold(gotHash, wantHash) {
			return fmt.Errorf(
				"%s: file %q hash mismatch: manifest has %s, bundle has %s",
				category, want.Name, wantHash, gotHash,
			)
		}
	}

	return nil
}

func copyTarIntoMemory(tarReader *tar.Reader) (fs.StatFS, error) {
	// create the memfs instance, and create the directories we need
	sourceFS := afero.NewIOFS(afero.NewMemMapFs())
	initialDirs := []string{
		"/" + PathProfiles,
		"/" + PathRuleTypes,
		"/" + PathDataSources,
	}

	for _, dir := range initialDirs {
		if err := sourceFS.MkdirAll(dir, 0700); err != nil {
			return nil, fmt.Errorf("error creating directory in memfs: %w", err)
		}
	}

	var memFile afero.File
	// used for error handling inside the loop
	defer func() {
		if memFile != nil {
			_ = memFile.Close()
		}
	}()

	// copy each file in the tar into the memfs
	for {
		header, err := tarReader.Next()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("error while iterating through tar: %w", err)
		}

		// assumption: we do not care about anything other than regular files
		// filter out relative paths to keep the static analysis tools happy
		if strings.Contains(header.Name, "..") || header.Typeflag != tar.TypeReg {
			continue
		}

		memFile, err = sourceFS.Create(header.Name)
		if err != nil {
			return nil, fmt.Errorf("error while creating memfs file: %w", err)
		}

		if _, err = io.Copy(memFile, tarReader); err != nil {
			return nil, fmt.Errorf("error while copying file into memfs: %w", err)
		}

		if err = memFile.Close(); err != nil {
			return nil, fmt.Errorf("error while closing memfs file: %w", err)
		}
	}

	// Remove the in-memory directories if they are empty
	for _, dir := range initialDirs {
		err := removeDirIfEmpty(sourceFS, dir)
		if err != nil {
			return nil, err
		}
	}

	return sourceFS, nil
}

func removeDirIfEmpty(sourceFS afero.IOFS, dir string) error {
	isEmpty, err := isDirEmpty(sourceFS, dir)
	if err != nil {
		return fmt.Errorf("error checking if directory is empty: %w", err)
	}
	if isEmpty {
		if err := sourceFS.Remove(dir); err != nil {
			return fmt.Errorf("error removing empty directory: %w", err)
		}
	}
	return nil
}

func isDirEmpty(sourceFS afero.IOFS, path string) (bool, error) {
	entries, err := sourceFS.ReadDir(path)
	if err != nil {
		return false, err
	}
	return len(entries) == 0, nil
}
