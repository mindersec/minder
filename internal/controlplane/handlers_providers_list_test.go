// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/util"
	cursorutil "github.com/mindersec/minder/internal/util/cursor"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
)

// listProvidersServer returns a server whose store holds n providers created
// one second apart, and answers ListProvidersByProjectIDPaginated like the
// query: providers created after the cursor, oldest first, at most Limit.
func listProvidersServer(t *testing.T, n int) (*Server, context.Context, *[]int32) {
	t.Helper()
	projectID := uuid.New()
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	stored := make([]db.Provider, n)
	for i := range stored {
		stored[i] = db.Provider{
			ID:         uuid.New(),
			Name:       fmt.Sprintf("provider-%02d", i),
			ProjectID:  projectID,
			CreatedAt:  start.Add(time.Duration(i) * time.Second),
			AuthFlows:  []db.AuthorizationFlow{db.AuthorizationFlowNone},
			Definition: []byte(`{}`),
		}
	}

	var limits []int32
	store := mockdb.NewMockStore(gomock.NewController(t))
	store.EXPECT().ListProvidersByProjectIDPaginated(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, p db.ListProvidersByProjectIDPaginatedParams) ([]db.Provider, error) {
			require.Equal(t, projectID, p.ProjectID)
			limits = append(limits, p.Limit)
			var out []db.Provider
			for _, prov := range stored {
				if p.CreatedAt.Valid && !prov.CreatedAt.After(p.CreatedAt.Time) {
					continue
				}
				if len(out) == int(p.Limit) {
					break
				}
				out = append(out, prov)
			}
			return out, nil
		}).AnyTimes()

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{ID: projectID},
	})
	return &Server{store: store, cfg: &serverconfig.Config{}}, ctx, &limits
}

// listAllProviders follows the cursor until it is empty and returns the
// provider names and the number of providers on each page.
func listAllProviders(t *testing.T, s *Server, ctx context.Context, limit int32) ([]string, []int) {
	t.Helper()
	names := []string{}
	var pages []int
	cursor := ""
	for range 20 {
		resp, err := s.ListProviders(ctx, &minderv1.ListProvidersRequest{Limit: limit, Cursor: cursor})
		require.NoError(t, err)
		pages = append(pages, len(resp.GetProviders()))
		for _, p := range resp.GetProviders() {
			names = append(names, p.GetName())
		}
		if resp.GetCursor() == "" {
			return names, pages
		}
		cursor = resp.GetCursor()
	}
	t.Fatal("cursor never became empty")
	return nil, nil
}

func TestListProvidersPages(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		providers int
		limit     int32
		wantPages []int
	}{
		{name: "partly filled single page", providers: 3, limit: 5, wantPages: []int{3}},
		{name: "exactly full single page", providers: 5, limit: 5, wantPages: []int{5}},
		{name: "partly filled last page", providers: 7, limit: 3, wantPages: []int{3, 3, 1}},
		{name: "exactly full last page", providers: 6, limit: 3, wantPages: []int{3, 3}},
		{name: "default limit of 10", providers: 12, limit: 0, wantPages: []int{10, 2}},
		{name: "no providers", providers: 0, limit: 5, wantPages: []int{0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, ctx, limits := listProvidersServer(t, tt.providers)

			names, pages := listAllProviders(t, s, ctx, tt.limit)

			require.Equal(t, tt.wantPages, pages, "providers per page; the last page must return an empty cursor")
			want := make([]string, tt.providers)
			for i := range want {
				want[i] = fmt.Sprintf("provider-%02d", i)
			}
			require.Equal(t, want, names, "every provider exactly once, in order")
			pageSize := tt.limit
			if pageSize == 0 {
				pageSize = 10
			}
			for _, l := range *limits {
				require.Equal(t, pageSize+1, l, "the store is asked for one extra row")
			}
		})
	}
}

func TestListProvidersMalformedCursor(t *testing.T) {
	t.Parallel()
	s, ctx, limits := listProvidersServer(t, 1)

	for _, cursor := range []string{
		"bm90LWEtdGltZQ==", // base64 for "not-a-time"
		"not_base64",
	} {
		_, err := s.ListProviders(ctx, &minderv1.ListProvidersRequest{Cursor: cursor})
		var nice *util.NiceStatus
		require.True(t, errors.As(err, &nice), "cursor %q: want a user-visible error, got %v", cursor, err)
		require.Equal(t, codes.InvalidArgument, nice.Code)
		require.Contains(t, nice.Details, "invalid cursor")
	}
	require.Empty(t, *limits, "a malformed cursor must not reach the store")

	// A valid cursor still works.
	valid := cursorutil.ProviderCursor{CreatedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	resp, err := s.ListProviders(ctx, &minderv1.ListProvidersRequest{Cursor: valid.String()})
	require.NoError(t, err)
	require.Len(t, resp.GetProviders(), 1)
}
