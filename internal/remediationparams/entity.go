// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package remediationparams

import (
	"errors"
	"fmt"

	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// ErrUnsupportedEntity is returned when a remediation type cannot act on
// the rule type's entity.
var ErrUnsupportedEntity = errors.New("unsupported entity")

// remediationEntities maps each remediation type that only works on one
// entity type to that entity type. Types not listed here, such as rest,
// work with any entity. Keep this in sync with the type assertions in the
// remediators created by internal/engine/actions/remediate/remediate.go.
var remediationEntities = map[string]pb.Entity{
	"pull_request":         pb.Entity_ENTITY_REPOSITORIES,
	"issue":                pb.Entity_ENTITY_REPOSITORIES,
	"gh_branch_protection": pb.Entity_ENTITY_REPOSITORIES,
	"pull_request_comment": pb.Entity_ENTITY_PULL_REQUESTS,
}

// ValidateEntity checks that a remediation of the given type can act on
// entities of the given type. Without this check, a rule type with a
// mismatched remediation is stored and then fails on every evaluation.
func ValidateEntity(remediationType string, entity pb.Entity) error {
	want, ok := remediationEntities[remediationType]
	if !ok || entity == want {
		return nil
	}
	return fmt.Errorf("%w: %s remediation only supports %s entities, got %s",
		ErrUnsupportedEntity, remediationType, want.ToString(), entity.ToString())
}
