// SPDX-FileCopyrightText: Copyright 2025 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package datasource

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"buf.build/go/protoyaml"
	"github.com/go-openapi/loads"
	"github.com/go-openapi/spec"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/structpb"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// validParseFormat returns an error if the parse format is not supported.
func validParseFormat(parseFormat string) error {
	if parseFormat != "" && parseFormat != "json" {
		return fmt.Errorf("unsupported parse format %q, supported values: json, empty string", parseFormat)
	}
	return nil
}

// CmdGenerate returns a cobra command for the 'datasource generate' subcommand.
func CmdGenerate() *cobra.Command {
	var generateCmd = &cobra.Command{
		Use:     "generate",
		Aliases: []string{"gen"},
		Short:   "generate datasource code from an OpenAPI specification",
		Long: `The 'datasource generate' subcommand allows you to generate datasource code from an OpenAPI
specification`,
		RunE:         generateCmdRun,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
	}

	generateCmd.Flags().String("parse", "json", "response parse format (supported: json, empty string for raw string)")

	return generateCmd
}

// parseOpenAPI parses an OpenAPI specification from a byte slice.
func parseOpenAPI(filepath string) (*spec.Swagger, error) {
	doc, err := loads.Spec(filepath)
	if err != nil {
		return nil, fmt.Errorf("failed to parse OpenAPI spec: %w", err)
	}

	return doc.Spec(), nil
}

func initDataSourceStruct(name string) *minderv1.DataSource {
	return &minderv1.DataSource{
		Version: minderv1.VersionV1,
		Type:    "data-source",
		Name:    name,
		Context: &minderv1.ContextV2{},
	}
}

func initDriverStruct() *minderv1.RestDataSource {
	return &minderv1.RestDataSource{
		Def: make(map[string]*minderv1.RestDataSource_Def),
	}
}

// maxDataSourceNameLen is the longest name DataSource.Validate accepts.
const maxDataSourceNameLen = 63

var nonNameChars = regexp.MustCompile("[^a-z0-9]+")

// swaggerTitleToDataSourceName converts the title to a valid data source name:
// lowercase letters and digits, with dashes in between.
func swaggerTitleToDataSourceName(title string) (string, error) {
	name := nonNameChars.ReplaceAllString(strings.ToLower(title), "-")
	if len(name) > maxDataSourceNameLen {
		name = name[:maxDataSourceNameLen]
	}
	name = strings.Trim(name, "-")
	if name == "" {
		return "", fmt.Errorf("cannot derive a data source name from title %q", title)
	}
	return name, nil
}

// joinEndpoint joins the base path and an operation path. url.JoinPath escapes
// "{" and "}", but the REST data source expands the endpoint as a URI template,
// so the braces around path parameters have to stay literal.
func joinEndpoint(basepath, path string) (string, error) {
	//nolint:gosec // both paths come from the OpenAPI document the user passed in
	p, err := url.JoinPath(basepath, path)
	if err != nil {
		return "", err
	}
	return strings.NewReplacer("%7B", "{", "%7D", "}").Replace(p), nil
}

// swaggerToDataSource generates datasource code from an OpenAPI specification.
func swaggerToDataSource(cmd *cobra.Command, swagger *spec.Swagger, parseFormat string) error {
	ds, err := generateDataSource(cmd, swagger, parseFormat)
	if err != nil {
		return err
	}
	return writeDataSource(cmd.OutOrStdout(), ds)
}

// generateDataSource builds the data source definition. Paths and methods are
// visited in sorted order so the output, and any collision error, is stable.
func generateDataSource(cmd *cobra.Command, swagger *spec.Swagger, parseFormat string) (*minderv1.DataSource, error) {
	if swagger.Info == nil {
		return nil, fmt.Errorf("info section is required in OpenAPI spec")
	}

	name, err := swaggerTitleToDataSourceName(swagger.Info.Title)
	if err != nil {
		return nil, err
	}
	ds := initDataSourceStruct(name)
	drv := initDriverStruct()
	ds.Driver = &minderv1.DataSource_Rest{Rest: drv}

	// Add the OpenAPI specification to the DataSource
	basepath := swagger.BasePath
	if basepath == "" {
		return nil, fmt.Errorf("base path is required in OpenAPI spec")
	}

	var paths map[string]spec.PathItem
	if swagger.Paths != nil {
		paths = swagger.Paths.Paths
	}

	// opSources records which operation produced each generated name.
	opSources := make(map[string]string)
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		p, err := joinEndpoint(basepath, path)
		if err != nil {
			cmd.PrintErrf("error joining path %s and basepath %s: %v\n Skipping", path, basepath, err)
			continue
		}

		ops := operations(paths[path])
		for _, method := range slices.Sorted(maps.Keys(ops)) {
			op := ops[method]
			opName := generateOpName(method, path)
			source := method + " " + path
			if prev, ok := opSources[opName]; ok {
				return nil, fmt.Errorf("operations %q and %q both map to the name %q", prev, source, opName)
			}
			opSources[opName] = source
			// Create a new REST DataSource definition
			def := &minderv1.RestDataSource_Def{
				Method:   method,
				Endpoint: p,
				Parse:    parseFormat,
			}

			is := paramsToInputSchema(op.Parameters)

			if requiresMsgBody(method) {
				def.Body = &minderv1.RestDataSource_Def_BodyFromField{
					BodyFromField: "body",
				}

				// Add the `body` field to the input schema
				is = inputSchemaForBody(is)
			}

			pbs, err := structpb.NewStruct(is)
			if err != nil {
				return nil, fmt.Errorf("error creating input schema: %w", err)
			}

			def.InputSchema = pbs

			// Add the operation to the DataSource
			drv.Def[opName] = def
		}
	}

	return ds, nil
}

// Generates an operation name for a data source. Note that these names
// must be unique within a data source. They also should be only alphanumeric
// characters and underscores
func generateOpName(method, path string) string {
	// Replace all non-alphanumeric characters with underscores
	re := regexp.MustCompile("[^a-zA-Z0-9]+")
	return re.ReplaceAllString(fmt.Sprintf("%s_%s", strings.ToLower(method), strings.ToLower(path)), "_")
}

func operations(p spec.PathItem) map[string]*spec.Operation {
	out := make(map[string]*spec.Operation)
	for mstr, op := range map[string]*spec.Operation{
		http.MethodGet:     p.Get,
		http.MethodPut:     p.Put,
		http.MethodPost:    p.Post,
		http.MethodDelete:  p.Delete,
		http.MethodOptions: p.Options,
		http.MethodHead:    p.Head,
		http.MethodPatch:   p.Patch,
	} {
		if op != nil {
			out[mstr] = op
		}
	}

	return out
}

func requiresMsgBody(method string) bool {
	return method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch
}

func paramsToInputSchema(params []spec.Parameter) map[string]any {
	if len(params) == 0 {
		return nil
	}

	is := map[string]any{
		"type":       "object",
		"properties": make(map[string]any),
	}

	for _, p := range params {
		is["properties"].(map[string]any)[p.Name] = map[string]any{
			// TODO: Add support for more types
			"type": "string",
		}

		if p.Required {
			// structpb only accepts []any for lists, not []string.
			if _, ok := is["required"]; !ok {
				is["required"] = make([]any, 0)
			}

			is["required"] = append(is["required"].([]any), p.Name)
		}
	}

	return is
}

func inputSchemaForBody(is map[string]any) map[string]any {
	if is == nil {
		is = map[string]any{
			"type":       "object",
			"properties": make(map[string]any),
		}
	}

	is["properties"].(map[string]any)["body"] = map[string]any{
		"type": "object",
	}

	// The REST data source rejects a body_from_field key that is neither
	// required nor has a default.
	required, _ := is["required"].([]any)
	if !slices.Contains(required, any("body")) {
		is["required"] = append(required, "body")
	}

	return is
}

func writeDataSource(w io.Writer, ds *minderv1.DataSource) error {
	// Convert the DataSource to YAML
	dsYAML, err := protoyaml.MarshalOptions{
		Indent: 2,
	}.Marshal(ds)
	if err != nil {
		return fmt.Errorf("error marshalling DataSource to YAML: %w", err)
	}

	// Write the YAML to a file
	if _, err := w.Write(dsYAML); err != nil {
		return fmt.Errorf("error writing DataSource to file: %w", err)
	}

	return nil
}

// generateCmdRun is the entry point for the 'datasource generate' command.
func generateCmdRun(cmd *cobra.Command, args []string) error {
	// We've already validated that there is exactly one argument via the cobra.ExactArgs(1) call
	filePath := args[0]

	parseFormat, err := cmd.Flags().GetString("parse")
	if err != nil {
		return fmt.Errorf("error getting parse flag: %w", err)
	}

	if err := validParseFormat(parseFormat); err != nil {
		return err
	}

	// Parse the OpenAPI specification
	swagger, err := parseOpenAPI(filePath)
	if err != nil {
		return fmt.Errorf("error parsing OpenAPI spec: %w", err)
	}

	return swaggerToDataSource(cmd, swagger, parseFormat)
}
