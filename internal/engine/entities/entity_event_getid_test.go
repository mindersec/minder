// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package entities

import (
	"testing"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestEntityInfoWrapper_GetIDMalformedOwnershipID(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		typ   minderv1.Entity
		key   string
		value string
	}{
		{name: "repository", typ: minderv1.Entity_ENTITY_REPOSITORIES, key: repositoryIDEventKey, value: "not-a-uuid"},
		{name: "artifact", typ: minderv1.Entity_ENTITY_ARTIFACTS, key: artifactIDEventKey, value: "12345"},
		{name: "pull request", typ: minderv1.Entity_ENTITY_PULL_REQUESTS, key: pullRequestIDEventKey, value: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			eiw := NewEntityInfoWrapper()
			eiw.Type = tc.typ
			eiw.OwnershipData[tc.key] = tc.value

			var id uuid.UUID
			var err error
			require.NotPanics(t, func() {
				id, err = eiw.GetID()
			})
			require.Error(t, err)
			require.Equal(t, uuid.Nil, id)
		})
	}
}

func TestEntityInfoWrapper_GetIDValidOwnershipID(t *testing.T) {
	t.Parallel()

	want := uuid.New()
	eiw := NewEntityInfoWrapper()
	eiw.Type = minderv1.Entity_ENTITY_REPOSITORIES
	eiw.OwnershipData[repositoryIDEventKey] = want.String()

	got, err := eiw.GetID()
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestParseEntityEvent_MalformedRepositoryIDDoesNotPanicOnGetID(t *testing.T) {
	t.Parallel()

	payload, err := protojson.Marshal(&minderv1.Repository{Name: "test", RepoId: 123})
	require.NoError(t, err)

	msg := message.NewMessage("", payload)
	msg.Metadata.Set(ProjectIDEventKey, uuid.NewString())
	msg.Metadata.Set(ProviderIDEventKey, uuid.NewString())
	msg.Metadata.Set(EntityTypeEventKey, minderv1.Entity_ENTITY_REPOSITORIES.ToString())
	msg.Metadata.Set(repositoryIDEventKey, "not-a-uuid")

	got, err := ParseEntityEvent(msg)
	require.NoError(t, err)
	require.NotNil(t, got)

	var id uuid.UUID
	require.NotPanics(t, func() {
		id, err = got.GetID()
	})
	require.Error(t, err)
	require.Equal(t, uuid.Nil, id)
}
