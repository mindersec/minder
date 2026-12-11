// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/go-git/go-billy/v5/util"
	"github.com/rs/zerolog"
	"google.golang.org/protobuf/proto"

	"github.com/mindersec/minder/internal/engine/interfaces"
	"github.com/mindersec/minder/internal/remediationparams"
)

const (
	// minderDeleteModification deletes files matching the given patterns
	minderDeleteModification = remediationparams.MethodDelete
)

var _ fsModifier = (*deleteModification)(nil)

type deleteModification struct {
	fsChangeSet
	config remediationparams.DeleteConfig
}

var _ modificationConstructor = newDeleteModification

func newDeleteModification(
	params *modificationConstructorParams,
) (fsModifier, error) {
	var confMap map[string]any
	if params.prCfg.GetParams() != nil {
		confMap = params.prCfg.Params.AsMap()
	}

	conf, err := remediationparams.ParseDeleteConfig(confMap)
	if err != nil {
		return nil, err
	}

	return &deleteModification{
		fsChangeSet: fsChangeSet{
			fs: params.bfs,
		},
		config: *conf,
	}, nil
}

func (d *deleteModification) createFsModEntries(
	ctx context.Context,
	_ proto.Message,
	_ interfaces.ActionsParams,
) error {
	seen := make(map[string]struct{})

	for _, pattern := range d.config.Patterns {
		matches, err := util.Glob(d.fs, pattern.Pattern)
		if err != nil {
			return fmt.Errorf("cannot glob pattern %s: %w", pattern.Pattern, err)
		}

		for _, match := range matches {
			normalized := filepath.ToSlash(filepath.Clean(match))
			if _, ok := seen[normalized]; ok {
				continue
			}

			// Skip directories: billy's Remove fails on non-empty dirs. Lstat
			// does not follow links, so a matched link is removed as a link.
			info, err := d.fs.Lstat(normalized)
			if err != nil {
				return fmt.Errorf("cannot stat %s: %w", normalized, err)
			}
			if info.IsDir() {
				zerolog.Ctx(ctx).
					Debug().
					Str("path", normalized).
					Msg("skipping directory match; minder.delete only removes files")
				continue
			}

			seen[normalized] = struct{}{}
			d.entries = append(d.entries, &fsEntry{
				Path:   normalized,
				Delete: true,
			})
		}
	}

	return nil
}

func (d *deleteModification) modifyFs() ([]*fsEntry, error) {
	if err := d.writeEntries(); err != nil {
		return nil, fmt.Errorf("cannot write entries: %w", err)
	}
	return d.entries, nil
}
