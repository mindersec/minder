// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package reconcilers

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	entityMessage "github.com/mindersec/minder/internal/entities/handlers/message"
	stubeventer "github.com/mindersec/minder/internal/events/stubs"
	ghprop "github.com/mindersec/minder/internal/providers/github/properties"
	managerMock "github.com/mindersec/minder/internal/providers/manager/mock"
	"github.com/mindersec/minder/internal/reconcilers/messages"
	repoMock "github.com/mindersec/minder/internal/repositories/mock"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	"github.com/mindersec/minder/pkg/eventer/constants"
	providerMock "github.com/mindersec/minder/pkg/providers/v1/mock"
)

var (
	testProviderID = uuid.New()
	testProjectID  = uuid.New()
	testRepoID     = uuid.New()
)

func Test_handleRepoReconcilerEvent(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name            string
		expectedPublish bool
		expectedErr     bool
		entityID        uuid.UUID
		topic           string
	}{
		{
			name:            "valid event",
			topic:           constants.TopicQueueRefreshEntityByIDAndEvaluate,
			entityID:        testRepoID,
			expectedPublish: true,
			expectedErr:     false,
		},
		{
			// this is the case for gitlab. We test here that the event is published for the repo, but no errors occur
			// in this case the current code will issue the reconcile for the repo, but stop without a fatal error
			// just before reconciling artifacts - we verify that because if we hit the artifacts path, we would have
			// a bunch of other mocks to call
			name:            "event with string as upstream ID does publish",
			topic:           constants.TopicQueueRefreshEntityByIDAndEvaluate,
			entityID:        testRepoID,
			expectedPublish: true,
			expectedErr:     false,
		},
		{
			name:            "event with no upstream ID",
			entityID:        uuid.Nil,
			expectedPublish: false,
			expectedErr:     false,
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			msg, err := messages.NewRepoReconcilerMessage(testProviderID, scenario.entityID, testProjectID)
			require.NoError(t, err)
			require.NotNil(t, msg)

			stubEventer := &stubeventer.StubEventer{}
			reconciler, err := NewReconciler(nil, stubEventer, nil, nil, nil, nil)
			require.NoError(t, err)
			require.NotNil(t, reconciler)

			err = reconciler.handleRepoReconcilerEvent(msg)
			if scenario.expectedErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			if scenario.expectedPublish {
				require.Equal(t, 1, len(stubEventer.Sent))
				require.Contains(t, stubEventer.Topics, scenario.topic)
			} else {
				require.Equal(t, 0, len(stubEventer.Sent))
			}
		})
	}
}

func TestReconcileOpenPullRequests(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		count     int
		listError bool
	}{
		{name: "no open pull requests"},
		{name: "one open pull request", count: 1},
		{name: "full page", count: 100},
		{name: "multiple pages", count: 101},
		{name: "list failure", listError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			provMgr := managerMock.NewMockProviderManager(ctrl)
			gh := providerMock.NewMockGitHub(ctrl)
			repos := repoMock.NewMockRepositoryService(ctrl)
			evt := &stubeventer.StubEventer{}
			reconciler, err := NewReconciler(nil, evt, nil, provMgr, repos, nil)
			require.NoError(t, err)

			provMgr.EXPECT().InstantiateFromID(gomock.Any(), testProviderID).Return(gh, nil)
			repos.EXPECT().GetRepositoryById(gomock.Any(), testRepoID, testProjectID).
				Return(&pb.Repository{Owner: "mindersec", Name: "minder", RepoId: 42}, nil)
			for page := 1; page <= (tc.count/100)+1; page++ {
				start := (page - 1) * 100
				end := min(start+100, tc.count)
				prs := make([]*github.PullRequest, 0, end-start)
				for n := start; n < end; n++ {
					prs = append(prs, &github.PullRequest{ID: github.Int64(int64(n + 100)), Number: github.Int(n + 1)})
				}
				var listErr error
				if tc.listError {
					listErr = errors.New("GitHub unavailable")
				}
				gh.EXPECT().ListPullRequests(gomock.Any(), "mindersec", "minder", &github.PullRequestListOptions{
					State: "open", ListOptions: github.ListOptions{Page: page, PerPage: 100},
				}).Return(prs, listErr)
				if tc.listError {
					break
				}
			}

			err = reconciler.handleRepositoryReconcilerEvent(context.Background(), &messages.RepoReconcilerEvent{
				Provider: testProviderID, EntityID: testRepoID, Project: testProjectID, DiscoverPullRequests: true,
			})
			if tc.listError {
				require.ErrorContains(t, err, "GitHub unavailable")
			} else {
				require.NoError(t, err)
			}
			require.Len(t, evt.Sent, tc.count+1)
			require.Contains(t, evt.Topics, constants.TopicQueueRefreshEntityByIDAndEvaluate)
			if tc.count > 0 {
				require.Contains(t, evt.Topics, constants.TopicQueueOriginatingEntityAdd)
				for i, msg := range evt.Sent[1:] {
					payload, err := entityMessage.ToEntityRefreshAndDo(msg)
					require.NoError(t, err)
					require.Equal(t, pb.Entity_ENTITY_PULL_REQUESTS, payload.Entity.Type)
					require.Equal(t, pb.Entity_ENTITY_REPOSITORIES, payload.Originator.Type)
					require.Equal(t, "github", payload.Hint.ProviderImplementsHint)
					require.Equal(t, fmt.Sprintf("mindersec/minder/%d", i+1), payload.Entity.GetByProps[properties.PropertyName])
					require.Equal(t, fmt.Sprintf("%d", i+100), payload.Entity.GetByProps[properties.PropertyUpstreamID])
					require.Equal(t, "42", payload.Originator.GetByProps[properties.PropertyUpstreamID])
					require.Equal(t, "opened", payload.Entity.GetByProps[ghprop.PullPropertyAction])
				}
			}
		})
	}
}
