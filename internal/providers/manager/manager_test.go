// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package manager_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/db"
	mockgithub "github.com/mindersec/minder/internal/providers/github/mock"
	"github.com/mindersec/minder/internal/providers/manager"
	mockmanager "github.com/mindersec/minder/internal/providers/manager/mock"
	"github.com/mindersec/minder/internal/providers/mock/fixtures"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

type configMatcher struct {
	expected json.RawMessage
	t        *testing.T
}

func (m *configMatcher) Matches(x interface{}) bool {
	actual, ok := x.(json.RawMessage)
	if !ok {
		return false
	}

	var exp, got interface{}

	if err := json.Unmarshal(m.expected, &exp); err != nil {
		return false
	}
	if err := json.Unmarshal(actual, &got); err != nil {
		return false
	}
	if !cmp.Equal(exp, got) {
		m.t.Logf("config mismatch for %s\n", cmp.Diff(actual, m.expected))
		return false
	}
	return true
}

func (m *configMatcher) String() string {
	return fmt.Sprintf("is equal to %+v", m.expected)
}

func TestProviderManager_PatchProviderConfig(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name          string
		FieldMask     []string
		Provider      *db.Provider
		CurrentConfig json.RawMessage
		Patch         map[string]any
		MergedConfig  json.RawMessage
		ExpectedError string
		ValidConfig   bool
	}{
		{
			Name:          "Enabling the auto_enroll field",
			Provider:      githubAppProvider,
			CurrentConfig: json.RawMessage(`{ "github-app": {} }`),
			Patch: map[string]any{
				"auto_registration": map[string]any{
					"enabled": []string{"repository"},
				},
			},
			MergedConfig: json.RawMessage(`{"auto_registration":{"enabled":["repository"]}}`),
			ValidConfig:  true,
		},
		{
			Name:          "Disabling the auto_enroll field",
			Provider:      githubAppProvider,
			CurrentConfig: json.RawMessage(`{ "auto_registration": { "enabled": ["repository"] }, "github-app": {}}`),
			Patch:         map[string]any{},
			MergedConfig:  json.RawMessage(`{}`),
			ValidConfig:   true,
		},
		{
			Name:          "Invalid config doesn't call the store.Update method",
			Provider:      githubAppProvider,
			CurrentConfig: json.RawMessage(`{ "auto_registration": { "enabled": ["repository"] }, "github-app": {}}`),
			Patch: map[string]any{
				"auto_registration": map[string]any{
					"enabled": []string{"my_little_pony"},
				},
			},
			ValidConfig:   false,
			ExpectedError: "error validating provider config: invalid config",
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			ctx := context.Background()
			store := fixtures.NewProviderStoreMock()(ctrl)
			classManager := mockmanager.NewMockProviderClassManager(ctrl)

			classManager.EXPECT().GetSupportedClasses().
				Return([]db.ProviderClass{db.ProviderClassGithubApp}).
				Times(1)
			provManager, closer, err := manager.NewProviderManager(ctx, store, classManager)
			require.NoError(t, err)

			defer closer()

			dbProvider := providerWithClass(scenario.Provider.Class, providerWithConfig(scenario.CurrentConfig))
			store.EXPECT().GetByNameInSpecificProject(ctx, scenario.Provider.ProjectID, scenario.Provider.Name).
				Return(dbProvider, nil).
				Times(1)

			if scenario.ValidConfig {
				configPatchJson, err := json.Marshal(scenario.Patch)
				require.NoError(t, err)

				classManager.EXPECT().MarshallConfig(ctx, dbProvider.Class, &configMatcher{t: t, expected: configPatchJson}).
					Return(configPatchJson, nil).
					Times(1)
				store.EXPECT().Update(ctx, dbProvider.ID, dbProvider.ProjectID,
					&configMatcher{t: t, expected: scenario.MergedConfig}).
					Return(nil).
					Times(1)
			} else {
				classManager.EXPECT().MarshallConfig(ctx, dbProvider.Class, gomock.Any()).
					Return(nil, errors.New("invalid config")).
					Times(1)
				store.EXPECT().Update(ctx, dbProvider.ID, dbProvider.ProjectID, gomock.Any()).
					Times(0)
			}

			err = provManager.PatchProviderConfig(ctx, scenario.Provider.Name, scenario.Provider.ProjectID, scenario.Patch)
			if scenario.ExpectedError != "" {
				require.ErrorContains(t, err, scenario.ExpectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestProviderManager_CreateFromConfig(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name              string
		Provider          *db.Provider
		Config            json.RawMessage
		ExpectedError     string
		ValidateConfigErr bool
	}{
		{
			Name:          "CreateFromConfig returns error when provider class has no associated manager",
			Provider:      githubAppProvider,
			ExpectedError: "unexpected provider class",
		},
		{
			Name:     "CreateFromConfig creates a github provider with default configuration",
			Provider: providerWithClass(db.ProviderClassGithub),
			Config:   json.RawMessage(`{ github: {} }`),
		},
		{
			Name:     "CreateFromConfig creates a github provider with custom configuration",
			Provider: providerWithClass(db.ProviderClassGithub, providerWithConfig(json.RawMessage(`{ github: { key: value} }`))),
			Config:   json.RawMessage(`{ github: { key: value} }`),
		},
		{
			Name:              "CreateFromConfig returns an error when the config is invalid",
			Provider:          providerWithClass(db.ProviderClassGithub, providerWithConfig(json.RawMessage(`{ github: { key: value} }`))),
			Config:            json.RawMessage(`{ github: { key: value} }`),
			ExpectedError:     "invalid provider configuration",
			ValidateConfigErr: true,
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := context.Background()

			store := fixtures.NewProviderStoreMock()(ctrl)

			classManager := mockmanager.NewMockProviderClassManager(ctrl)
			classManager.EXPECT().GetSupportedClasses().Return([]db.ProviderClass{db.ProviderClassGithub}).MaxTimes(1)
			if scenario.ValidateConfigErr {
				classManager.EXPECT().MarshallConfig(gomock.Any(), scenario.Provider.Class, scenario.Config).
					Return(nil, fmt.Errorf("invalid config")).MaxTimes(1)
			} else {
				classManager.EXPECT().MarshallConfig(gomock.Any(), scenario.Provider.Class, scenario.Config).
					Return(scenario.Config, nil).MaxTimes(1)
				classManager.EXPECT().GetProviderClassInfo(scenario.Provider.Class).Return(&minderv1.ProviderClassInfo{
					Class: string(scenario.Provider.Class),
					SupportedProviderTypes: []minderv1.ProviderType{
						minderv1.ProviderType_PROVIDER_TYPE_GITHUB,
					},
					SupportedAuthFlows: []minderv1.AuthorizationFlow{
						minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT,
					},
				}, nil).MaxTimes(1)
			}

			expectedProvider := providerWithClass(scenario.Provider.Class, providerWithConfig(scenario.Config))
			store.EXPECT().Create(
				gomock.Any(),
				scenario.Provider.Class,
				scenario.Provider.Name,
				scenario.Provider.ProjectID,
				scenario.Config,
				[]db.ProviderType{db.ProviderTypeGithub},
				[]db.AuthorizationFlow{db.AuthorizationFlowUserInput},
			).Return(expectedProvider, nil).MaxTimes(1)

			provManager, closer, err := manager.NewProviderManager(ctx, store, classManager)
			require.NoError(t, err)

			defer closer()

			newProv, err := provManager.CreateFromConfig(ctx, scenario.Provider.Class, scenario.Provider.ProjectID, scenario.Provider.Name, scenario.Config)
			if scenario.ExpectedError != "" {
				require.ErrorContains(t, err, scenario.ExpectedError)
			} else {
				require.NoError(t, err)
				require.Equal(t, newProv, expectedProvider)
			}
		})
	}
}

// Test both create by name/project, and create by ID together.
// This is because the test logic is basically identical.
func TestProviderManager_Instantiate(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name               string
		Provider           *db.Provider
		ProviderStoreSetup fixtures.ProviderStoreMockBuilder
		LookupType         lookupType
		ExpectedError      string
	}{
		{
			Name:               "InstantiateFromID returns error when DB lookup fails",
			Provider:           githubProvider,
			LookupType:         byID,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithFailedGetByID),
			ExpectedError:      "error retrieving db record",
		},
		{
			Name:               "InstantiateFromNameProject returns error when DB lookup fails",
			Provider:           githubProvider,
			LookupType:         byName,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithFailedGetByName),
			ExpectedError:      "error retrieving db record",
		},
		{
			Name:               "InstantiateFromID returns error when provider class has no associated manager",
			Provider:           githubAppProvider,
			LookupType:         byID,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithSuccessfulGetByID(githubAppProvider)),
			ExpectedError:      "unexpected provider class",
		},
		{
			Name:               "InstantiateFromNameProject returns error when provider class has no associated manager",
			Provider:           githubAppProvider,
			LookupType:         byName,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithSuccessfulGetByName(githubAppProvider)),
			ExpectedError:      "unexpected provider class",
		},
		{
			Name:               "InstantiateFromID calls manager and returns provider",
			Provider:           githubProvider,
			LookupType:         byID,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithSuccessfulGetByID(githubProvider)),
		},
		{
			Name:               "InstantiateFromNameProject calls manager and returns provider",
			Provider:           githubProvider,
			LookupType:         byName,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithSuccessfulGetByName(githubProvider)),
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := context.Background()

			store := scenario.ProviderStoreSetup(ctrl)
			classManager := mockmanager.NewMockProviderClassManager(ctrl)
			provider := mockgithub.NewMockGitHub(ctrl)
			classManager.EXPECT().Build(gomock.Any(), gomock.Any()).Return(provider, nil).MaxTimes(1)
			classManager.EXPECT().GetSupportedClasses().Return([]db.ProviderClass{db.ProviderClassGithub}).MaxTimes(1)
			provManager, closer, err := manager.NewProviderManager(ctx, store, classManager)
			require.NoError(t, err)

			defer closer()

			if scenario.LookupType == byName {
				_, err = provManager.InstantiateFromNameProject(ctx, scenario.Provider.Name, scenario.Provider.ProjectID)
			} else {
				_, err = provManager.InstantiateFromID(ctx, scenario.Provider.ID)
			}

			if scenario.ExpectedError != "" {
				require.ErrorContains(t, err, scenario.ExpectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestProviderManager_BulkInstantiateByTrait(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name               string
		Provider           *db.Provider
		ProviderStoreSetup fixtures.ProviderStoreMockBuilder
		InstantiationFails bool
		ExpectedError      string
	}{
		{
			Name:               "InstantiateFromID returns error when DB lookup fails",
			Provider:           githubProvider,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithFailedGetByTraitInHierarchy),
			ExpectedError:      "error retrieving db record",
		},
		{
			Name:               "BulkInstantiateByTrait returns name of provider which could not be instantiated",
			Provider:           githubAppProvider,
			InstantiationFails: true,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithSuccessfulGetByTraitInHierarchy(githubProvider)),
		},
		{
			Name:               "BulkInstantiateByTrait calls manager and returns provider",
			Provider:           githubProvider,
			InstantiationFails: false,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithSuccessfulGetByTraitInHierarchy(githubProvider)),
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := context.Background()

			store := scenario.ProviderStoreSetup(ctrl)
			classManager := mockmanager.NewMockProviderClassManager(ctrl)
			provider := mockgithub.NewMockGitHub(ctrl)
			if scenario.InstantiationFails {
				classManager.EXPECT().Build(gomock.Any(), gomock.Any()).Return(nil, errors.New("oh no"))
			} else {
				classManager.EXPECT().Build(gomock.Any(), gomock.Any()).Return(provider, nil).MaxTimes(1)
			}
			classManager.EXPECT().GetSupportedClasses().Return([]db.ProviderClass{db.ProviderClassGithub}).MaxTimes(1)
			provManager, closer, err := manager.NewProviderManager(ctx, store, classManager)
			require.NoError(t, err)

			defer closer()

			success, fail, err := provManager.BulkInstantiateByTrait(ctx, scenario.Provider.ProjectID, db.ProviderTypeRepoLister, "")
			if scenario.ExpectedError != "" {
				require.ErrorContains(t, err, scenario.ExpectedError)
			} else if scenario.InstantiationFails {
				require.Len(t, fail, 1)
				require.Empty(t, success)
				require.Equal(t, scenario.Provider.Name, fail[0])
			} else {
				require.Len(t, success, 1)
				require.Empty(t, fail)
				require.Equal(t, manager.NameProviderTuple{
					Name:     scenario.Provider.Name,
					Provider: provider,
				}, success[scenario.Provider.ID])
			}
		})
	}
}

// Test both delete by name/project, and create by ID together.
// This is because the test logic is basically identical.
func TestProviderManager_Delete(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name               string
		Provider           *db.Provider
		ProviderStoreSetup fixtures.ProviderStoreMockBuilder
		CleanupSucceeds    bool
		LookupType         lookupType
		ExpectedError      string
	}{
		{
			Name:               "DeleteByID returns error when DB lookup fails",
			Provider:           githubProvider,
			LookupType:         byID,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithFailedGetByIDProject),
			ExpectedError:      "error retrieving db record",
		},
		{
			Name:               "DeleteByName returns error when DB lookup fails",
			Provider:           githubProvider,
			LookupType:         byName,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithFailedGetByNameInSpecificProject),
			ExpectedError:      "error retrieving db record",
		},
		{
			Name:               "DeleteByID returns error when provider class has no associated manager",
			Provider:           githubAppProvider,
			LookupType:         byID,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithSuccessfulGetByIDProject(githubAppProvider)),
			ExpectedError:      "unexpected provider class",
		},
		{
			Name:               "DeleteByName returns error when provider class has no associated manager",
			Provider:           githubAppProvider,
			LookupType:         byName,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithSuccessfulGetByNameInSpecificProject(githubAppProvider)),
			ExpectedError:      "unexpected provider class",
		},
		{
			Name:               "DeleteByID returns error when provider-specific cleanup fails",
			Provider:           githubProvider,
			LookupType:         byID,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithSuccessfulGetByIDProject(githubProvider)),
			CleanupSucceeds:    false,
			ExpectedError:      "error while cleaning up provider",
		},
		{
			Name:               "DeleteByName returns error when provider-specific cleanup fails",
			Provider:           githubProvider,
			LookupType:         byName,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(fixtures.WithSuccessfulGetByNameInSpecificProject(githubProvider)),
			CleanupSucceeds:    false,
			ExpectedError:      "error while cleaning up provider",
		},
		{
			Name:            "DeleteByID returns error when provider cannot be deleted from the database",
			Provider:        githubProvider,
			LookupType:      byID,
			CleanupSucceeds: true,
			ExpectedError:   "error while deleting provider from DB",
			ProviderStoreSetup: fixtures.NewProviderStoreMock(
				fixtures.WithSuccessfulGetByIDProject(githubProvider),
				fixtures.WithFailedDelete,
			),
		},
		{
			Name:            "DeleteByName returns error when provider cannot be deleted from the database",
			Provider:        githubProvider,
			LookupType:      byName,
			CleanupSucceeds: true,
			ExpectedError:   "error while deleting provider from DB",
			ProviderStoreSetup: fixtures.NewProviderStoreMock(
				fixtures.WithSuccessfulGetByNameInSpecificProject(githubProvider),
				fixtures.WithFailedDelete,
			),
		},
		{
			Name:            "DeleteByID calls manager and returns provider",
			Provider:        githubProvider,
			LookupType:      byID,
			CleanupSucceeds: true,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(
				fixtures.WithSuccessfulGetByIDProject(githubProvider),
				fixtures.WithSuccessfulDelete(githubProvider),
			),
		},
		{
			Name:            "DeleteByName calls manager and returns provider",
			Provider:        githubProvider,
			LookupType:      byName,
			CleanupSucceeds: true,
			ProviderStoreSetup: fixtures.NewProviderStoreMock(
				fixtures.WithSuccessfulGetByNameInSpecificProject(githubProvider),
				fixtures.WithSuccessfulDelete(githubProvider),
			),
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := context.Background()

			store := scenario.ProviderStoreSetup(ctrl)
			classManager := mockmanager.NewMockProviderClassManager(ctrl)
			classManager.EXPECT().GetSupportedClasses().Return([]db.ProviderClass{db.ProviderClassGithub}).MaxTimes(1)
			if scenario.CleanupSucceeds {
				classManager.EXPECT().Delete(gomock.Any(), gomock.Any()).Return(nil)
			} else {
				classManager.EXPECT().Delete(gomock.Any(), gomock.Any()).Return(errors.New("oh no")).MaxTimes(1)
			}
			provManager, closer, err := manager.NewProviderManager(ctx, store, classManager)
			require.NoError(t, err)

			defer closer()

			if scenario.LookupType == byName {
				err = provManager.DeleteByName(ctx, scenario.Provider.Name, scenario.Provider.ProjectID)
			} else {
				err = provManager.DeleteByID(ctx, scenario.Provider.ID, scenario.Provider.ProjectID)
			}

			if scenario.ExpectedError != "" {
				require.ErrorContains(t, err, scenario.ExpectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

var (
	referenceProvider = db.Provider{
		Name:       "test-provider",
		ID:         uuid.New(),
		ProjectID:  uuid.New(),
		Implements: []db.ProviderType{db.ProviderTypeRepoLister},
	}
	githubAppProvider = providerWithClass(db.ProviderClassGithubApp)
	githubProvider    = providerWithClass(db.ProviderClassGithub)
)

type createProviderOpt func(*db.Provider)

func providerWithConfig(config json.RawMessage) createProviderOpt {
	return func(p *db.Provider) {
		p.Definition = config
	}
}

func providerWithClass(class db.ProviderClass, opts ...createProviderOpt) *db.Provider {
	newProvider := referenceProvider
	newProvider.Class = class

	for _, opt := range opts {
		opt(&newProvider)
	}

	return &newProvider
}

type lookupType int

const (
	byID lookupType = iota
	byName
)

func TestProviderManager_CacheInvalidationOnPatch(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx := context.Background()
	store := fixtures.NewProviderStoreMock()(ctrl)
	classManager := mockmanager.NewMockProviderClassManager(ctrl)

	initialDB := providerWithClass(db.ProviderClassGithub, providerWithConfig(json.RawMessage(`{"github":{}}`)))
	patchedDB := providerWithClass(db.ProviderClassGithub, providerWithConfig(json.RawMessage(`{"github":{"endpoint":"https://ghe.example.com/"}}`)))
	initialProv := mockgithub.NewMockGitHub(ctrl)
	patchedProv := mockgithub.NewMockGitHub(ctrl)

	classManager.EXPECT().GetSupportedClasses().Return([]db.ProviderClass{db.ProviderClassGithub}).Times(1)
	provManager, closer, err := manager.NewProviderManager(ctx, store, classManager)
	require.NoError(t, err)
	defer closer()

	// Warm both cache keys via ID and (project, name).
	store.EXPECT().GetByID(ctx, initialDB.ID).Return(initialDB, nil).Times(1)
	classManager.EXPECT().Build(ctx, initialDB).Return(initialProv, nil).Times(1)
	got, err := provManager.InstantiateFromID(ctx, initialDB.ID)
	require.NoError(t, err)
	require.Same(t, initialProv, got)

	gotByName, err := provManager.InstantiateFromNameProject(ctx, initialDB.Name, initialDB.ProjectID)
	require.NoError(t, err)
	require.Same(t, initialProv, gotByName)

	// Patch config.
	patch := map[string]any{"github": map[string]any{"endpoint": "https://ghe.example.com/"}}
	patchBytes, err := json.Marshal(patch)
	require.NoError(t, err)
	store.EXPECT().GetByNameInSpecificProject(ctx, initialDB.ProjectID, initialDB.Name).Return(initialDB, nil).Times(1)
	classManager.EXPECT().MarshallConfig(ctx, initialDB.Class, patchBytes).Return(patchedDB.Definition, nil).Times(1)
	store.EXPECT().Update(ctx, initialDB.ID, initialDB.ProjectID, patchedDB.Definition).Return(nil).Times(1)

	require.NoError(t, provManager.PatchProviderConfig(ctx, initialDB.Name, initialDB.ProjectID, patch))

	// Both lookups must rebuild with the updated record rather than returning initialProv.
	store.EXPECT().GetByID(ctx, initialDB.ID).Return(patchedDB, nil).Times(1)
	classManager.EXPECT().Build(ctx, patchedDB).Return(patchedProv, nil).Times(1)
	gotAfterPatch, err := provManager.InstantiateFromID(ctx, initialDB.ID)
	require.NoError(t, err)
	require.Same(t, patchedProv, gotAfterPatch)

	gotByNameAfterPatch, err := provManager.InstantiateFromNameProject(ctx, initialDB.Name, initialDB.ProjectID)
	require.NoError(t, err)
	require.Same(t, patchedProv, gotByNameAfterPatch)
}

func TestProviderManager_CacheInvalidationOnDelete(t *testing.T) {
	t.Parallel()

	t.Run("DeleteByID evicts name cache too", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		ctx := context.Background()
		store := fixtures.NewProviderStoreMock()(ctrl)
		classManager := mockmanager.NewMockProviderClassManager(ctrl)

		dbProv := providerWithClass(db.ProviderClassGithub)
		builtProv := mockgithub.NewMockGitHub(ctrl)

		classManager.EXPECT().GetSupportedClasses().Return([]db.ProviderClass{db.ProviderClassGithub}).Times(1)
		provManager, closer, err := manager.NewProviderManager(ctx, store, classManager)
		require.NoError(t, err)
		defer closer()

		store.EXPECT().GetByName(ctx, dbProv.ProjectID, dbProv.Name).Return(dbProv, nil).Times(1)
		classManager.EXPECT().Build(ctx, dbProv).Return(builtProv, nil).Times(1)
		got, err := provManager.InstantiateFromNameProject(ctx, dbProv.Name, dbProv.ProjectID)
		require.NoError(t, err)
		require.Same(t, builtProv, got)

		store.EXPECT().GetByIDProject(ctx, dbProv.ID, dbProv.ProjectID).Return(dbProv, nil).Times(1)
		classManager.EXPECT().Delete(ctx, dbProv).Return(nil).Times(1)
		store.EXPECT().Delete(ctx, dbProv.ID, dbProv.ProjectID).Return(nil).Times(1)
		require.NoError(t, provManager.DeleteByID(ctx, dbProv.ID, dbProv.ProjectID))

		store.EXPECT().GetByName(ctx, dbProv.ProjectID, dbProv.Name).Return(nil, errors.New("not found")).Times(1)
		_, err = provManager.InstantiateFromNameProject(ctx, dbProv.Name, dbProv.ProjectID)
		require.ErrorContains(t, err, "error retrieving db record")
	})

	t.Run("DeleteByName evicts ID cache too", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		ctx := context.Background()
		store := fixtures.NewProviderStoreMock()(ctrl)
		classManager := mockmanager.NewMockProviderClassManager(ctrl)

		dbProv := providerWithClass(db.ProviderClassGithub)
		builtProv := mockgithub.NewMockGitHub(ctrl)

		classManager.EXPECT().GetSupportedClasses().Return([]db.ProviderClass{db.ProviderClassGithub}).Times(1)
		provManager, closer, err := manager.NewProviderManager(ctx, store, classManager)
		require.NoError(t, err)
		defer closer()

		store.EXPECT().GetByID(ctx, dbProv.ID).Return(dbProv, nil).Times(1)
		classManager.EXPECT().Build(ctx, dbProv).Return(builtProv, nil).Times(1)
		got, err := provManager.InstantiateFromID(ctx, dbProv.ID)
		require.NoError(t, err)
		require.Same(t, builtProv, got)

		store.EXPECT().GetByNameInSpecificProject(ctx, dbProv.ProjectID, dbProv.Name).Return(dbProv, nil).Times(1)
		classManager.EXPECT().Delete(ctx, dbProv).Return(nil).Times(1)
		store.EXPECT().Delete(ctx, dbProv.ID, dbProv.ProjectID).Return(nil).Times(1)
		require.NoError(t, provManager.DeleteByName(ctx, dbProv.Name, dbProv.ProjectID))

		store.EXPECT().GetByID(ctx, dbProv.ID).Return(nil, errors.New("not found")).Times(1)
		_, err = provManager.InstantiateFromID(ctx, dbProv.ID)
		require.ErrorContains(t, err, "error retrieving db record")
	})
}

func TestProviderManager_SubprojectDoesNotRetainStaleNameCache(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx := context.Background()
	store := fixtures.NewProviderStoreMock()(ctrl)
	classManager := mockmanager.NewMockProviderClassManager(ctrl)

	childProjectID := uuid.New()
	parentProvDB := providerWithClass(db.ProviderClassGithub)
	parentProv := mockgithub.NewMockGitHub(ctrl)

	classManager.EXPECT().GetSupportedClasses().Return([]db.ProviderClass{db.ProviderClassGithub}).Times(1)
	provManager, closer, err := manager.NewProviderManager(ctx, store, classManager)
	require.NoError(t, err)
	defer closer()

	// Child project looks up inherited parent provider; it should reuse the parent's ID entry.
	store.EXPECT().GetByName(ctx, childProjectID, parentProvDB.Name).Return(parentProvDB, nil).Times(1)
	classManager.EXPECT().Build(ctx, parentProvDB).Return(parentProv, nil).Times(1)
	got, err := provManager.InstantiateFromNameProject(ctx, parentProvDB.Name, childProjectID)
	require.NoError(t, err)
	require.Same(t, parentProv, got)

	// Deleting parent provider must prevent subsequent child lookups from returning stale cache.
	store.EXPECT().GetByIDProject(ctx, parentProvDB.ID, parentProvDB.ProjectID).Return(parentProvDB, nil).Times(1)
	classManager.EXPECT().Delete(ctx, parentProvDB).Return(nil).Times(1)
	store.EXPECT().Delete(ctx, parentProvDB.ID, parentProvDB.ProjectID).Return(nil).Times(1)
	require.NoError(t, provManager.DeleteByID(ctx, parentProvDB.ID, parentProvDB.ProjectID))

	store.EXPECT().GetByName(ctx, childProjectID, parentProvDB.Name).Return(nil, errors.New("not found")).Times(1)
	_, err = provManager.InstantiateFromNameProject(ctx, parentProvDB.Name, childProjectID)
	require.ErrorContains(t, err, "error retrieving db record")
}
