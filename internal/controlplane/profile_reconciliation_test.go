// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/db/embedded"
	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/reconcilers"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/selectors"
	"github.com/mindersec/minder/pkg/eventer/constants"
	"github.com/mindersec/minder/pkg/profiles"
)

type profileReconciliationPublisher func(string, ...*message.Message) error

func (p profileReconciliationPublisher) Publish(topic string, messages ...*message.Message) error {
	return p(topic, messages...)
}

type failingProfileCommitStore struct{ db.Store }

func (*failingProfileCommitStore) Commit(tx *sql.Tx) error {
	if err := tx.Rollback(); err != nil {
		return err
	}
	return errors.New("injected commit failure")
}

func TestProfileReconciliationAfterCommit(t *testing.T) {
	t.Parallel()

	store, cancel, err := embedded.GetFakeStore()
	if cancel != nil {
		t.Cleanup(cancel)
	}
	require.NoError(t, err)
	ctx := context.Background()
	project, err := store.CreateProject(ctx, db.CreateProjectParams{Name: "profile-event-test", Metadata: []byte(`{}`)})
	require.NoError(t, err)
	_, err = store.CreateRuleType(ctx, db.CreateRuleTypeParams{
		Name: "test_rule", ProjectID: project.ID, Definition: []byte(`{"in_entity":"repository","ruleSchema":{}}`),
		SeverityValue: db.SeverityLow, ReleasePhase: db.ReleaseStatusAlpha,
	})
	require.NoError(t, err)
	ctx = engcontext.WithEntityContext(ctx, &engcontext.EntityContext{Project: engcontext.Project{ID: project.ID}})

	wantDisplayName := "created"
	var published int
	var failPublish bool
	publisher := profileReconciliationPublisher(func(topic string, messages ...*message.Message) error {
		published++
		require.Equal(t, constants.TopicQueueReconcileProfileInit, topic)
		require.Len(t, messages, 1)
		var event reconcilers.ProfileInitEvent
		require.NoError(t, json.Unmarshal(messages[0].Payload, &event))
		require.Equal(t, project.ID, event.Project)
		rows, err := store.ListProfilesByProjectIDAndLabel(ctx, db.ListProfilesByProjectIDAndLabelParams{ProjectID: project.ID})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, wantDisplayName, rows[0].Profile.DisplayName)
		if failPublish {
			return errors.New("publisher unavailable")
		}
		return nil
	})
	server := &Server{store: store, evt: publisher, profiles: profiles.NewProfileService(selectors.NewEnv())}
	created, err := server.CreateProfile(ctx, &minderv1.CreateProfileRequest{Profile: &minderv1.Profile{
		Name: "test-profile", DisplayName: wantDisplayName,
		Repository: []*minderv1.Profile_Rule{{Type: "test_rule", Def: &structpb.Struct{}}},
	}})
	require.NoError(t, err)
	require.Equal(t, 1, published)
	profile := created.GetProfile()

	wantDisplayName = "updated"
	profile.DisplayName = wantDisplayName
	updated, err := server.UpdateProfile(ctx, &minderv1.UpdateProfileRequest{Profile: profile})
	require.NoError(t, err)
	require.Equal(t, 2, published)

	wantDisplayName = "patched"
	_, err = server.PatchProfile(ctx, &minderv1.PatchProfileRequest{
		Id: profile.GetId(), Patch: &minderv1.Profile{DisplayName: wantDisplayName},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name"}},
	})
	require.NoError(t, err)
	require.Equal(t, 3, published)

	server.store = &failingProfileCommitStore{Store: store}
	_, err = server.CreateProfile(ctx, &minderv1.CreateProfileRequest{Profile: &minderv1.Profile{
		Name: "rolled-back", Repository: []*minderv1.Profile_Rule{{Type: "test_rule", Def: &structpb.Struct{}}},
	}})
	require.ErrorContains(t, err, "injected commit failure")
	failedUpdate := proto.Clone(updated.GetProfile()).(*minderv1.Profile)
	failedUpdate.DisplayName = "rolled back update"
	_, err = server.UpdateProfile(ctx, &minderv1.UpdateProfileRequest{Profile: failedUpdate})
	require.ErrorContains(t, err, "injected commit failure")
	_, err = server.PatchProfile(ctx, &minderv1.PatchProfileRequest{
		Id: profile.GetId(), Patch: &minderv1.Profile{DisplayName: "rolled back patch"},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name"}},
	})
	require.ErrorContains(t, err, "injected commit failure")
	require.Equal(t, 3, published)
	stored, err := store.GetProfileByID(ctx, db.GetProfileByIDParams{ID: uuid.MustParse(profile.GetId()), ProjectID: project.ID})
	require.NoError(t, err)
	require.Equal(t, "patched", stored.DisplayName)

	server.store = store
	wantDisplayName = "publication failure"
	failPublish = true
	_, err = server.PatchProfile(ctx, &minderv1.PatchProfileRequest{
		Id: profile.GetId(), Patch: &minderv1.Profile{DisplayName: wantDisplayName},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name"}},
	})
	require.NoError(t, err)
	require.Equal(t, 4, published)
}
