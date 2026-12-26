// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/rs/zerolog/log"

	"github.com/mindersec/minder/internal/util"
)

type fsEntry struct {
	contentTemplate *util.SafeTemplate
	pathTemplate    *util.SafeTemplate

	Path    string `json:"path"`
	Content string `json:"content"`
	Mode    string `json:"mode"`
	Delete  bool   `json:"delete,omitempty"`

	// explicitMode is set when the rule type gave the mode. Only then is it
	// applied to a file that already exists; otherwise an existing file keeps
	// its mode, and Mode is used only for new files.
	explicitMode bool
}

func (fe *fsEntry) write(fs billy.Filesystem) error {
	dirOsMode, err := filemode.Dir.ToOSFileMode()
	if err != nil {
		return fmt.Errorf("cannot get directory mode: %w", err)
	}
	if err := fs.MkdirAll(filepath.Dir(fe.Path), dirOsMode); err != nil {
		return fmt.Errorf("cannot create directory: %w", err)
	}

	parsedGitMode, err := filemode.New(fe.Mode)
	if err != nil {
		return fmt.Errorf("cannot parse mode: %w", err)
	}
	parsedOsMode, err := parsedGitMode.ToOSFileMode()
	if err != nil {
		return fmt.Errorf("cannot convert file mode: %w", err)
	}

	// OpenFile applies the mode only when it creates the file.
	_, statErr := fs.Lstat(fe.Path)
	existed := statErr == nil

	f, err := fs.OpenFile(fe.Path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, parsedOsMode)
	if err != nil {
		return fmt.Errorf("cannot create file: %w", err)
	}
	defer func() {
		err := f.Close()
		if err != nil {
			log.Error().Err(err).Msg("failed to close file")
		}
	}()

	_, err = io.WriteString(f, fe.Content)
	if err != nil {
		return fmt.Errorf("cannot write to file: %w", err)
	}

	if existed && fe.explicitMode {
		chmodFs, ok := fs.(billy.Chmod)
		if !ok {
			return fmt.Errorf("cannot set mode of %s: filesystem does not support chmod", fe.Path)
		}
		if err := chmodFs.Chmod(fe.Path, parsedOsMode); err != nil {
			return fmt.Errorf("cannot set mode of %s: %w", fe.Path, err)
		}
	}

	return nil
}

type fsChangeSet struct {
	fs      billy.Filesystem
	entries []*fsEntry
}

// errNoSummaryEntries indicates that a remediation plan contains no entries to summarize.
var errNoSummaryEntries = errors.New("no entries")

func (fcs *fsChangeSet) writeEntries() error {
	for i := range fcs.entries {
		entry := fcs.entries[i]

		if entry.Delete {
			if err := fcs.fs.Remove(entry.Path); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("cannot delete entry %s: %w", entry.Path, err)
			}
			continue
		}
		if err := entry.write(fcs.fs); err != nil {
			return fmt.Errorf("cannot write entry %s: %w", entry.Path, err)
		}
	}

	return nil
}

func (fcs *fsChangeSet) writeSummary(out io.Writer) error {
	// A nil or empty entries slice means there are no changes to preview.
	if len(fcs.entries) == 0 {
		return errNoSummaryEntries
	}

	entries := make([]fsEntry, 0, len(fcs.entries))
	for _, entry := range fcs.entries {
		preview := *entry
		if !entry.Delete && !entry.explicitMode {
			info, err := fcs.fs.Lstat(entry.Path)
			if err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("cannot inspect entry %s: %w", entry.Path, err)
			}
			if err == nil && info.Mode().IsRegular() {
				mode, err := filemode.NewFromOSFileMode(info.Mode())
				if err != nil {
					return fmt.Errorf("cannot determine mode of %s: %w", entry.Path, err)
				}
				preview.Mode = fmt.Sprintf("%06o", mode)
			}
		}
		entries = append(entries, preview)
	}

	// Encode ends the preview with a newline so the next write starts on its own line.
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(entries)
}
