// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package flags

const (
	// DockerHubProvider enables the DockerHub provider.
	DockerHubProvider Experiment = "dockerhub_provider"
	// QuayProvider enables the Quay.io provider.
	QuayProvider Experiment = "quay_provider"
	// GitLabProvider enables the GitLab provider.
	GitLabProvider Experiment = "gitlab_provider"
	// AlternateMessageDriver enables an alternate message driver.
	AlternateMessageDriver Experiment = "alternate_message_driver"
	// ProjectCreateDelete enables creating top-level projects and deleting them.
	ProjectCreateDelete Experiment = "project_create_delete"
	// AuthenticatedDataSources enables provider authentication for data sources.
	AuthenticatedDataSources Experiment = "authenticated_datasources"
	// RegoV1RefuseV0 rejects V0-only Rego when creating or updating rule
	// types.
	RegoV1RefuseV0 Experiment = "rego_v1_refuse_v0"
	// BlockDryRun rejects dry_run actions when writing profiles on the server.
	BlockDryRun Experiment = "block_dry_run"
	// TrustyEvaluator enables the trusty evaluator. Defaults to off as the
	// Trusty API has been shut down.
	TrustyEvaluator Experiment = "trusty_evaluator"
)
