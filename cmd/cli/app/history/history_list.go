// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cast"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/util/cli"
	"github.com/mindersec/minder/internal/util/cli/table"
	"github.com/mindersec/minder/internal/util/cli/table/layouts"
	"github.com/mindersec/minder/internal/util/cli/types"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List history",
	Long:  `The history list subcommand lets you list history within Minder.`,
	Args:  cobra.NoArgs,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		if err := viper.BindPFlags(cmd.Flags()); err != nil {
			return fmt.Errorf("error binding flags: %w", err)
		}
		format := viper.GetString("output")

		return app.IsOutputFormatSupported(format)
	},
	RunE: listCommand,
}

const (
	defaultPageSize = 25
)

// listCommand is the history "list" subcommand
func listCommand(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true

	from, err := timeFilter(cmd, "from")
	if err != nil {
		return err
	}
	to, err := timeFilter(cmd, "to")
	if err != nil {
		return err
	}

	client, cleanup, err := cli.GetCLIClient(cmd, minderv1.NewEvalResultsServiceClient)
	if err != nil {
		return err
	}
	defer cleanup()

	project := viper.GetString("project")
	profileName := viper.GetStringSlice("profile-name")
	entityName := viper.GetStringSlice("entity-name")
	entityType := viper.GetStringSlice("entity-type")
	evalStatus := viper.GetStringSlice("eval-status")
	remediationStatus := viper.GetStringSlice("remediation-status")
	alertStatus := viper.GetStringSlice("alert-status")
	labels := viper.GetStringSlice("label")

	// page options
	cursorStr := viper.GetString("cursor")
	size := viper.GetUint32("size")

	format := viper.GetString("output")

	// validate the filters which need validation
	if err := validatedFilter(evalStatus, evalStatuses); err != nil {
		return err
	}

	if err := validatedFilter(remediationStatus, remediationStatuses); err != nil {
		return err
	}

	if err := validatedFilter(alertStatus, alertStatuses); err != nil {
		return err
	}

	if err := validatedFilter(entityType, entityTypes); err != nil {
		return err
	}

	// list all the things
	req := &minderv1.ListEvaluationHistoryRequest{
		Context:        &minderv1.Context{Project: &project},
		EntityType:     entityType,
		EntityName:     entityName,
		ProfileName:    profileName,
		Status:         evalStatus,
		Remediation:    remediationStatus,
		Alert:          alertStatus,
		LabelFilter:    labels,
		From:           from,
		To:             to,
		Cursor:         cursorFromOptions(cursorStr, size),
		IncludeOutputs: viper.GetBool("include-outputs"),
	}

	resp, err := client.ListEvaluationHistory(cmd.Context(), req)
	if err != nil {
		return cli.MessageAndError("Error getting evaluation history", err)
	}

	switch format {
	case app.JSON, app.YAML:
		return cli.PrintProto(cmd, format, resp)
	case app.Table:
		printTable(cmd.OutOrStdout(), resp, viper.GetBool("emoji"))
	}

	return nil
}

func timeFilter(cmd *cobra.Command, name string) (*timestamppb.Timestamp, error) {
	if !cmd.Flags().Lookup(name).Changed {
		return nil, nil
	}
	value, err := cast.ToTimeE(viper.Get(name))
	if err != nil {
		return nil, fmt.Errorf("invalid --%s time: %w", name, err)
	}
	if value.Year() == 0 {
		return nil, fmt.Errorf(
			"invalid --%s time %q: include a full date, such as 2026-12-17 or 2026-12-17T10:00:00Z",
			name, viper.GetString(name),
		)
	}
	return timestamppb.New(value), nil
}

func cursorFromOptions(cursorStr string, size uint32) *minderv1.Cursor {
	var cursor *minderv1.Cursor
	if cursorStr != "" || size != 0 {
		cursor = &minderv1.Cursor{}
	}
	if cursorStr != "" {
		cursor.Cursor = cursorStr
	}
	if size != 0 {
		cursor.Size = size
	}
	return cursor
}

func printTable(w io.Writer, resp *minderv1.ListEvaluationHistoryResponse, emoji bool) {
	historyTable := table.New(table.Simple, layouts.Default, w,
		[]string{"Time", "Entity", "Rule", "Status", "ID"}).
		SetAutoMerge(true).
		SetNoWrap(4)

	renderRuleEvaluationStatusTable(resp.Data, historyTable, emoji)
	historyTable.Render()
	fmt.Fprintln(w, "")
	if next := getNext(resp); next != nil {
		// Ordering is fixed for evaluation history
		// log and the next page points to older
		// records.
		fmt.Fprintf(w, "Older records: %s\n",
			cli.CursorStyle.Render(next.Cursor))
	}
	if prev := getPrev(resp); prev != nil {
		// Ordering is fixed for evaluation history
		// log and the previous page points to newer
		// records.
		fmt.Fprintf(w, "Newer records: %s\n",
			cli.CursorStyle.Render(prev.Cursor))
	}
}

func getNext(resp *minderv1.ListEvaluationHistoryResponse) *minderv1.Cursor {
	if resp.Page != nil && resp.Page.Next != nil {
		return resp.Page.Next
	}
	return nil
}

func getPrev(resp *minderv1.ListEvaluationHistoryResponse) *minderv1.Cursor {
	if resp.Page != nil && resp.Page.Prev != nil {
		return resp.Page.Prev
	}
	return nil
}

func validatedFilter(filters []string, acceptedValues []string) error {
	for _, filter := range filters {
		if !slices.Contains(acceptedValues, filter) {
			return fmt.Errorf("unexpected filter value %s expected one of %s", filter, strings.Join(acceptedValues, ", "))
		}
	}
	return nil
}

func renderRuleEvaluationStatusTable(
	statuses []*minderv1.EvaluationHistory,
	t table.Table,
	emoji bool,
) {
	//Multi level sort to guarantee perfect AutoMerge blocks
	slices.SortFunc(statuses, func(a, b *minderv1.EvaluationHistory) int {
		timeA := a.EvaluatedAt.AsTime().Format(time.DateTime)
		timeB := b.EvaluatedAt.AsTime().Format(time.DateTime)

		//Sort by Time (Descending - newest at top)
		if sort := strings.Compare(timeB, timeA); sort != 0 {
			return sort
		}

		//Sort by Rule Name (Ascending) -> Groups identical rules together
		if sort := strings.Compare(a.Rule.Name, b.Rule.Name); sort != 0 {
			return sort
		}

		//Sort by Entity Name (Ascending)
		return strings.Compare(a.Entity.Name, b.Entity.Name)
	})

	for _, eval := range statuses {
		t.AddRowWithColor(
			layouts.NoColor(eval.EvaluatedAt.AsTime().Format(time.DateTime)),
			layouts.NoColor(eval.Entity.Name),
			layouts.NoColor(eval.Rule.Name),
			table.GetStatusIcon(types.HistoryStatus(eval), emoji),
			layouts.NoColor(eval.GetId()),
		)
	}
}

func init() {
	historyCmd.AddCommand(listCmd)

	basicMsg := "Filter evaluation history list by %s - one of %s"
	evalFilterMsg := fmt.Sprintf(basicMsg, "evaluation status", strings.Join(evalStatuses, ", "))
	remediationFilterMsg := fmt.Sprintf(basicMsg, "remediation status", strings.Join(remediationStatuses, ", "))
	alertFilterMsg := fmt.Sprintf(basicMsg, "alert status", strings.Join(alertStatuses, ", "))
	entityTypesMsg := fmt.Sprintf(basicMsg, "entity type", strings.Join(entityTypes, ", "))

	// Flags
	listCmd.Flags().StringSlice("profile-name", nil, "Filter evaluation history list by profile name")
	listCmd.Flags().StringSlice("entity-name", nil, "Filter evaluation history list by entity name")
	listCmd.Flags().StringSlice("entity-type", nil, entityTypesMsg)
	listCmd.Flags().StringSlice("eval-status", nil, evalFilterMsg)
	listCmd.Flags().StringSlice("remediation-status", nil, remediationFilterMsg)
	listCmd.Flags().StringSlice("alert-status", nil, alertFilterMsg)
	listCmd.Flags().StringSliceP("label", "l", nil, "Filter evaluation history list by label")
	if err := listCmd.Flags().MarkHidden("label"); err != nil {
		listCmd.Printf("Error hiding flag: %s", err)
		os.Exit(1)
	}
	listCmd.Flags().String("from", "", "Filter evaluation history list by time")
	listCmd.Flags().String("to", "", "Filter evaluation history list by time")
	listCmd.Flags().StringP("cursor", "c", "", "Fetch previous or next page from the list")
	listCmd.Flags().Uint64P("size", "s", defaultPageSize, "Change the number of items fetched")
	listCmd.Flags().Bool("emoji", true, "Use emojis in the output")
	listCmd.Flags().Bool("include-outputs", false,
		"Include structured rule evaluation outputs (only shown for json and yaml formats)")
}

// TODO: we should have a common set of enums and validators in `internal`

var evalStatuses = []string{
	string(db.EvalStatusTypesPending),
	string(db.EvalStatusTypesFailure),
	string(db.EvalStatusTypesError),
	string(db.EvalStatusTypesSuccess),
	string(db.EvalStatusTypesSkipped),
}

var remediationStatuses = []string{
	string(db.RemediationStatusTypesPending),
	string(db.RemediationStatusTypesFailure),
	string(db.RemediationStatusTypesError),
	string(db.RemediationStatusTypesSuccess),
	string(db.RemediationStatusTypesSkipped),
	string(db.RemediationStatusTypesNotAvailable),
}

var alertStatuses = []string{
	string(db.AlertStatusTypesOff),
	string(db.AlertStatusTypesOn),
	string(db.AlertStatusTypesError),
	string(db.AlertStatusTypesSkipped),
	string(db.AlertStatusTypesNotAvailable),
}

var entityTypes = []string{
	string(db.EntitiesRepository),
	string(db.EntitiesBuildEnvironment),
	string(db.EntitiesArtifact),
	string(db.EntitiesPullRequest),
}
