// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	"github.com/mindersec/minder/internal/util/cli/table"
	"github.com/mindersec/minder/internal/util/cli/table/layouts"
	"github.com/mindersec/minder/internal/util/cli/types"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

var getCmd = &cobra.Command{
	Use:   "get",
	Short: "Get evaluation history details",
	Long:  `The history get subcommand lets you retrieve details for an evaluation history record within Minder.`,
	Args:  cobra.NoArgs,
	PreRunE: func(cmd *cobra.Command, _ []string) error {
		if err := viper.BindPFlags(cmd.Flags()); err != nil {
			return fmt.Errorf("error binding flags: %w", err)
		}
		format := viper.GetString("output")

		return app.IsOutputFormatSupported(format)
	},
	RunE: getCommand,
}

func getCommand(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true

	client, cleanup, err := cli.GetCLIClient(cmd, minderv1.NewEvalResultsServiceClient)
	if err != nil {
		return err
	}
	defer cleanup()

	project := viper.GetString("project")
	id := viper.GetString("id")
	format := viper.GetString("output")

	req := &minderv1.GetEvaluationHistoryRequest{
		Id:             id,
		Context:        &minderv1.Context{Project: &project},
		IncludeOutputs: true,
	}

	resp, err := client.GetEvaluationHistory(cmd.Context(), req)
	if err != nil {
		return cli.MessageAndError("Error getting evaluation history", err)
	}

	eval := resp.GetEvaluation()
	if eval == nil {
		return fmt.Errorf("evaluation not found")
	}

	switch format {
	case app.JSON, app.YAML:
		return cli.PrintProto(cmd, format, eval)
	case app.Table:
		return printHistoryDetailTable(cmd.OutOrStdout(), eval, viper.GetBool("emoji"))
	}

	return nil
}

func printHistoryDetailTable(w io.Writer, eval *minderv1.EvaluationHistory, emoji bool) error {
	t := table.New(table.Simple, layouts.Default, w, []string{"Key", "Value"})

	t.AddRow("ID", eval.GetId())
	if eval.GetEvaluatedAt() != nil {
		t.AddRow("Evaluated At", eval.GetEvaluatedAt().AsTime().Format(time.DateTime))
	}
	t.AddRowWithColor(layouts.NoColor("Status"), table.GetStatusIcon(types.HistoryStatus(eval), emoji))

	if ent := eval.GetEntity(); ent != nil {
		t.AddRow("Entity", ent.GetName())
		t.AddRow("Entity Type", ent.GetType().ToString())
		t.AddRow("Entity ID", ent.GetId())
	}

	if rule := eval.GetRule(); rule != nil {
		t.AddRow("Profile", rule.GetProfile())
		t.AddRow("Rule", rule.GetName())
		t.AddRow("Rule Type", rule.GetRuleType())
		if sev := formatSeverity(rule.GetSeverity()); sev != "" {
			t.AddRow("Severity", sev)
		}
	}

	if evalStatus := eval.GetStatus(); evalStatus != nil {
		t.AddRow("Evaluation Status", evalStatus.GetStatus())
		if details := strings.TrimSpace(evalStatus.GetDetails()); details != "" {
			t.AddRow("Evaluation Details", details)
		}
	}

	if alert := eval.GetAlert(); alert != nil {
		t.AddRow("Alert Status", alert.GetStatus())
		if details := strings.TrimSpace(alert.GetDetails()); details != "" {
			t.AddRow("Alert Details", details)
		}
	}

	if rem := eval.GetRemediation(); rem != nil {
		t.AddRow("Remediation Status", rem.GetStatus())
		if details := strings.TrimSpace(rem.GetDetails()); details != "" {
			t.AddRow("Remediation Details", details)
		}
	}

	t.Render()

	if out := eval.GetStatus().GetOutput(); hasEvalOutput(out) {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out.AsInterface()); err != nil {
			return fmt.Errorf("error formatting evaluation output: %w", err)
		}
		fmt.Fprintf(w, "\nOutput:\n%s", buf.String())
	}

	return nil
}

func formatSeverity(sev *minderv1.Severity) string {
	if sev == nil || sev.GetValue() == minderv1.Severity_VALUE_UNSPECIFIED {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(sev.GetValue().String(), "VALUE_"))
}

func hasEvalOutput(out *structpb.Value) bool {
	if out == nil || out.GetKind() == nil {
		return false
	}
	if _, isNull := out.GetKind().(*structpb.Value_NullValue); isNull {
		return false
	}
	return true
}

func init() {
	historyCmd.AddCommand(getCmd)

	getCmd.Flags().StringP("id", "i", "", "ID of the evaluation history record to get")
	getCmd.Flags().Bool("emoji", true, "Use emojis in the output")
	if err := getCmd.MarkFlagRequired("id"); err != nil {
		getCmd.Printf("Error marking flag required: %s", err)
		os.Exit(1)
	}
}
