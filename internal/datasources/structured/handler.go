// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package structured

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-git/go-billy/v5"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/types/known/structpb"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	v1datasources "github.com/mindersec/minder/pkg/datasources/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
)

const (
	jsonType decoderType = "json"
	yamlType decoderType = "yaml"
	tomlType decoderType = "toml"
)

type decoder interface {
	Parse(io.Reader) (any, error)
	Extensions() []string
}

type decoderType string

type decoderEntry struct {
	decoderType decoderType
	decoder     decoder
}

// Catalog of decoders enabled by default, ordered for deterministic fallback.
// YAML is last because yaml.v3 accepts arbitrary plain text (such as TOML) as a scalar string.
var decoders = []decoderEntry{
	{decoderType: jsonType, decoder: &jsonDecoder{}},
	{decoderType: tomlType, decoder: &tomlDecoder{}},
	{decoderType: yamlType, decoder: &yamlDecoder{}},
}

var _ v1datasources.DataSourceFuncDef = (*structHandler)(nil)

// ErrorNoFileMatchInPath triggers if the path specification can't match a
// file in the filesystem received by the data source.
var ErrorNoFileMatchInPath = errors.New("no file matched through path specification")

type structHandler struct {
	Path *minderv1.StructDataSource_Def_Path
}

func newHandlerFromDef(def *minderv1.StructDataSource_Def) (*structHandler, error) {
	if def == nil {
		return nil, errors.New("data source handler definition is nil")
	}

	return &structHandler{
		Path: def.GetPath(),
	}, nil
}

// openFirstAlternative tries to open the main path and return an open file. If
// not found, it will try the defined alternatives returning the first one.
// If paths are directories, they will be ignored. Returns an error if no path
// corresponds to a file that can be opened.
func openFirstAlternative(fs billy.Filesystem, mainPath string, alternatives []string) (billy.File, error) {
	if mainPath == "" && len(alternatives) == 0 {
		return nil, errors.New("no file specified in data source definition")
	}
	if mainPath != "" {
		alternatives = append([]string{mainPath}, alternatives...)
	}

	for _, p := range alternatives {
		s, err := fs.Stat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("error checking path: %w", err)
		}

		if s.IsDir() {
			continue
		}

		f, err := fs.Open(p)
		if err != nil {
			return nil, fmt.Errorf("opening file: %w", err)
		}

		return f, nil
	}
	return nil, ErrorNoFileMatchInPath
}

// parseFileAlternatives takes a path and alternative locations and parses
// the first available
func parseFileAlternatives(fs billy.Filesystem, mainPath string, alternatives []string) (any, error) {
	f, err := openFirstAlternative(fs, mainPath, alternatives)
	if err != nil {
		// If no file was found, we don't return an error but nil
		// we want rules to not error but to get a blank struct
		if errors.Is(err, ErrorNoFileMatchInPath) {
			log.Info().Err(err).Msg("error validating datasource function arguments")
			return nil, nil
		}
		return nil, err
	}
	return parseFile(f)
}

func tryDecode(f billy.File, d decoder) (any, bool, error) {
	if _, err := f.Seek(0, 0); err != nil {
		return nil, false, fmt.Errorf("unable to rewind file: %w", err)
	}
	res, err := d.Parse(f)
	if err != nil {
		return nil, false, nil
	}
	return res, true, nil
}

// parseFile parses an open file using the configured parsers
func parseFile(f billy.File) (any, error) {
	// Get the file extension, perhaps we can shortcut before trying
	// to brute force through all decoders
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(f.Name())), ".")
	tried := make(map[decoderType]struct{}, len(decoders))
	if ext != "" {
		for _, entry := range decoders {
			if !slices.Contains(entry.decoder.Extensions(), ext) {
				continue
			}
			res, ok, err := tryDecode(f, entry.decoder)
			if err != nil {
				return nil, err
			}
			if ok {
				return res, nil
			}
			tried[entry.decoderType] = struct{}{}
		}
	}

	// no dice, try the rest of the decoders in deterministic order
	for _, entry := range decoders {
		if _, ok := tried[entry.decoderType]; ok {
			continue
		}
		res, ok, err := tryDecode(f, entry.decoder)
		if err != nil {
			return nil, err
		}
		if ok {
			return res, nil
		}
	}
	return nil, errors.New("unable to parse structured data with any of the available decoders")
}

// Call parses the structured data from the billy filesystem in the context
func (sh *structHandler) Call(_ context.Context, ingest *interfaces.Ingested, _ any) (any, error) {
	if ingest == nil || ingest.Fs == nil {
		return nil, fmt.Errorf("filesystem not found in execution context")
	}

	return parseFileAlternatives(ingest.Fs, sh.Path.GetFileName(), sh.Path.GetAlternatives())
}

func (*structHandler) GetArgsSchema() *structpb.Struct {
	return nil
}

// ValidateArgs is just a stub as the structured data source does not have arguments
func (*structHandler) ValidateArgs(any) error {
	return nil
}

// ValidateUpdate
func (*structHandler) ValidateUpdate(*structpb.Struct) error {
	return nil
}
