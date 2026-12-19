// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/mindersec/minder/pkg/config"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
)

const (
	// countSubscriptionsQuery runs on every `migrate up` to catch resources
	// still linked to a removed bundle subscription. It must be removed in
	// the same change that drops the subscription_id columns, or later
	// upgrades will fail with a missing-column error. Tracked in
	// https://github.com/mindersec/minder/issues/7501.
	countSubscriptionsQuery = `
		SELECT
			(SELECT count(*) FROM profiles WHERE subscription_id IS NOT NULL),
			(SELECT count(*) FROM rule_type WHERE subscription_id IS NOT NULL),
			(SELECT count(*) FROM data_sources WHERE subscription_id IS NOT NULL)`

	clearProfilesSubscriptionsQuery = `
		UPDATE profiles SET subscription_id = NULL WHERE subscription_id IS NOT NULL`

	clearRuleTypesSubscriptionsQuery = `
		UPDATE rule_type SET subscription_id = NULL WHERE subscription_id IS NOT NULL`

	clearDataSourcesSubscriptionsQuery = `
		UPDATE data_sources SET subscription_id = NULL WHERE subscription_id IS NOT NULL`
)

// subscriptionCounts records how many rows in each resource table still carry
// a legacy bundle subscription association.
type subscriptionCounts struct {
	Profiles    int64
	RuleTypes   int64
	DataSources int64
}

// Total returns the total number of rows still associated with a subscription.
func (c subscriptionCounts) Total() int64 {
	return c.Profiles + c.RuleTypes + c.DataSources
}

// String returns the per-table counts in a stable, human-readable form.
func (c subscriptionCounts) String() string {
	return fmt.Sprintf("profiles=%d, rule_type=%d, data_sources=%d",
		c.Profiles, c.RuleTypes, c.DataSources)
}

// countRemainingSubscriptions returns the number of profiles, rule types, and
// data sources that still reference a bundle subscription.
func countRemainingSubscriptions(ctx context.Context, db *sql.DB) (subscriptionCounts, error) {
	var counts subscriptionCounts
	err := db.QueryRowContext(ctx, countSubscriptionsQuery).
		Scan(&counts.Profiles, &counts.RuleTypes, &counts.DataSources)
	if err != nil {
		return subscriptionCounts{}, fmt.Errorf("querying legacy subscription associations: %w", err)
	}
	return counts, nil
}

// retireSubscriptions clears subscription_id on all profiles, rule types, and
// data sources in a single transaction. It is idempotent: rows that are already
// cleared are left untouched. The returned counts reflect the rows updated by
// this call.
func retireSubscriptions(ctx context.Context, db *sql.DB) (subscriptionCounts, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return subscriptionCounts{}, fmt.Errorf("starting transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var counts subscriptionCounts
	updates := []struct {
		table string
		query string
		count *int64
	}{
		{"profiles", clearProfilesSubscriptionsQuery, &counts.Profiles},
		{"rule_type", clearRuleTypesSubscriptionsQuery, &counts.RuleTypes},
		{"data_sources", clearDataSourcesSubscriptionsQuery, &counts.DataSources},
	}
	for _, update := range updates {
		result, err := tx.ExecContext(ctx, update.query)
		if err != nil {
			return subscriptionCounts{},
				fmt.Errorf("clearing subscription_id on %s: %w", update.table, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return subscriptionCounts{},
				fmt.Errorf("reading affected rows for %s: %w", update.table, err)
		}
		*update.count = affected
	}

	if err := tx.Commit(); err != nil {
		return subscriptionCounts{}, fmt.Errorf("committing subscription retirement: %w", err)
	}
	return counts, nil
}

// checkAndRetireSubscriptions ensures that no resource rows still reference a
// removed bundle subscription after the schema has been migrated. When the
// retirement flag is set, existing associations are cleared first.
func checkAndRetireSubscriptions(ctx context.Context, cmd *cobra.Command, db *sql.DB) error {
	retire, err := cmd.Flags().GetBool("retire-subscriptions")
	if err != nil {
		return fmt.Errorf("error while getting retire-subscriptions flag: %w", err)
	}

	if retire {
		cleared, err := retireSubscriptions(ctx, db)
		if err != nil {
			return fmt.Errorf("error while clearing legacy subscription associations: %w", err)
		}
		printRetiredSubscriptions(cmd, cleared)
	}

	remaining, err := countRemainingSubscriptions(ctx, db)
	if err != nil {
		return fmt.Errorf("error while checking for legacy subscriptions: %w", err)
	}
	if remaining.Total() == 0 {
		return nil
	}

	return newSubscriptionsRemainingError(remaining)
}

// newSubscriptionsRemainingError builds the error returned by `migrate up` when
// legacy bundle subscription associations are still present.
func newSubscriptionsRemainingError(remaining subscriptionCounts) error {
	return fmt.Errorf(
		"found %d resource(s) still associated with removed bundle subscriptions (%s); "+
			"the schema was migrated, but these associations were left untouched\n"+
			"To clear them, run `migrate retire-subscriptions --yes` and re-run `migrate up --yes`, "+
			"or re-run `migrate up --retire-subscriptions --yes`\n"+
			"If you still use bundle subscriptions, stay on the release before this upgrade "+
			"and comment on https://github.com/mindersec/minder/issues/7501",
		remaining.Total(), remaining)
}

func printRetiredSubscriptions(cmd *cobra.Command, cleared subscriptionCounts) {
	fmt.Fprintf(cmd.OutOrStdout(), "Cleared subscription_id from %d profile(s), %d rule type(s), and %d data source(s)\n",
		cleared.Profiles, cleared.RuleTypes, cleared.DataSources)
}

// retireSubscriptionsCmd clears legacy bundle subscription associations.
var retireSubscriptionsCmd = &cobra.Command{
	Use:   "retire-subscriptions",
	Short: "clear legacy bundle subscription associations",
	Long: `Clear the subscription_id association on all profiles, rule types, and data
sources so that resources previously installed from bundles become ordinary
project resources. This command is idempotent and safe to run more than once.`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := config.ReadConfigFromViper[serverconfig.Config](viper.GetViper())
		if err != nil {
			return fmt.Errorf("unable to read config: %w", err)
		}

		ctx := serverconfig.LoggerFromConfigFlags(cfg.LoggingConfig).WithContext(context.Background())

		dbConn, _, err := cfg.Database.GetDBConnection(ctx)
		if err != nil {
			return fmt.Errorf("unable to connect to database: %w", err)
		}
		defer dbConn.Close()

		if !confirm(cmd, "This command will clear legacy bundle subscription associations") {
			return nil
		}

		cleared, err := retireSubscriptions(ctx, dbConn)
		if err != nil {
			return fmt.Errorf("unable to clear legacy subscription associations: %w", err)
		}

		printRetiredSubscriptions(cmd, cleared)
		return nil
	},
}

func init() {
	migrateCmd.AddCommand(retireSubscriptionsCmd)
}
