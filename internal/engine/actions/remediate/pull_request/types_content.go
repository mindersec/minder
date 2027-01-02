// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package pull_request provides the pull request remediation engine
package pull_request

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"google.golang.org/protobuf/proto"

	"github.com/mindersec/minder/internal/engine/interfaces"
	"github.com/mindersec/minder/internal/remediationparams"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// See minder.proto for more detailed documentation
const (
	// minderContentModification replaces the contents of a file with the given template
	minderContentModification = remediationparams.MethodContent
	// minderFrizbeeTagResolve replaces a github action tag with the appropriate checksum
	minderFrizbeeTagResolve = remediationparams.MethodReplaceTagsWithSHA
	// minderYQEvaluate evaluates a yq expression
	minderYQEvaluate = remediationparams.MethodYQEvaluate

	// ContentBytesLimit is the maximum number of bytes for the content
	ContentBytesLimit = 5120

	// PathBytesLimit is the maximum number of bytes for the path
	PathBytesLimit = 200
)

var _ fsModifier = (*contentModification)(nil)

type contentModification struct {
	fsChangeSet
	prCfg *pb.RuleType_Definition_Remediate_PullRequestRemediation
}

var _ modificationConstructor = newContentModification

func newContentModification(
	params *modificationConstructorParams,
) (fsModifier, error) {
	// validate
	if params.prCfg == nil {
		return nil, fmt.Errorf("pull request config cannot be nil")
	}

	if len(params.prCfg.Contents) == 0 {
		return nil, fmt.Errorf("pull request config contents cannot be empty")
	}

	for _, cnt := range params.prCfg.Contents {
		if cnt.Path == "" {
			return nil, fmt.Errorf("pull request config contents path cannot be empty")
		}
		if cnt.Content == "" {
			return nil, fmt.Errorf("pull request config contents content cannot be empty")
		}
	}

	entries, err := prConfigToEntries(params.prCfg)
	if err != nil {
		return nil, fmt.Errorf("cannot create PR entries: %w", err)
	}

	return &contentModification{
		prCfg: params.prCfg,
		fsChangeSet: fsChangeSet{
			entries: entries,
			fs:      params.bfs,
		},
	}, nil
}

func prConfigToEntries(prCfg *pb.RuleType_Definition_Remediate_PullRequestRemediation) ([]*fsEntry, error) {
	entries := make([]*fsEntry, len(prCfg.Contents))
	for i, cnt := range prCfg.Contents {
		contentTemplate, err := util.NewSafeTextTemplate(&cnt.Content, fmt.Sprintf("Content[%d]", i))
		if err != nil {
			return nil, fmt.Errorf("cannot parse content template (index %d): %w", i, err)
		}

		pathTemplate, err := util.NewSafeTextTemplate(&cnt.Path, fmt.Sprintf("Path[%d]", i))
		if err != nil {
			return nil, fmt.Errorf("cannot parse path template (index %d): %w", i, err)
		}

		mode := ghModeNonExecFile
		if cnt.GetMode() != "" {
			mode = *cnt.Mode
		}

		entries[i] = &fsEntry{
			Mode:            mode,
			explicitMode:    cnt.GetMode() != "",
			contentTemplate: contentTemplate,
			pathTemplate:    pathTemplate,
		}
	}

	return entries, nil
}

func (ca *contentModification) createFsModEntries(
	ctx context.Context,
	ent proto.Message,
	params interfaces.ActionsParams,
) error {
	data := map[string]interface{}{
		"Entity":  ent,
		"Params":  params.GetRule().Params,
		"Profile": params.GetRule().Def,
	}
	if params.GetEvalResult() != nil {
		data["EvalResultOutput"] = params.GetEvalResult().Output
	}
	changes := ca.entries[:0]
	written := make(map[string]bool)
	for i, entry := range ca.entries {
		content := new(bytes.Buffer)
		path := new(bytes.Buffer)

		if err := entry.contentTemplate.Execute(ctx, content, data, ContentBytesLimit); err != nil {
			return fmt.Errorf("cannot execute content template (index %d): %w", i, err)
		}

		if err := entry.pathTemplate.Execute(ctx, path, data, PathBytesLimit); err != nil {
			return fmt.Errorf("cannot execute path template (index %d): %w", i, err)
		}

		entry.Content = content.String()
		entry.Path = path.String()

		// A later template can undo an earlier write to the same path.
		// Compare with the checkout only until the first planned write.
		name := filepath.Join("/", entry.Path)
		if !written[name] && ca.unchanged(entry) {
			continue
		}
		written[name] = true
		changes = append(changes, entry)
	}
	ca.entries = changes
	return nil
}

// Skip a write only when the file already has the requested contents and mode.
func (ca *contentModification) unchanged(entry *fsEntry) bool {
	info, err := ca.fs.Stat(entry.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(entry.Content)) {
		return false
	}
	if entry.explicitMode {
		want, err := filemode.New(entry.Mode)
		if err != nil {
			return false
		}
		have, err := filemode.NewFromOSFileMode(info.Mode())
		if err != nil || have != want {
			return false
		}
	}

	f, err := ca.fs.Open(entry.Path)
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	return err == nil && string(data) == entry.Content
}

func (ca *contentModification) modifyFs() ([]*fsEntry, error) {
	err := ca.writeEntries()
	if err != nil {
		return nil, fmt.Errorf("cannot write entries: %w", err)
	}

	return ca.entries, nil
}
