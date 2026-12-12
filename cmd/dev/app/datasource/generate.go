// SPDX-FileCopyrightText: Copyright 2025 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package datasource

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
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

const maxDataSourceNameLen = 63

var invalidNameChars = regexp.MustCompile("[^a-z0-9_-]+")

// templateBraces undoes the escaping of path parameters by url.JoinPath. The
// endpoint is a URI template, so the braces have to stay as they are.
var templateBraces = strings.NewReplacer("%7B", "{", "%7D", "}")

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

// swaggerTitleToDataSourceName converts the title to a valid datasource name. It only
// contains lowercase letters, digits, dashes and underscores, and starts and ends with
// a letter or digit. It returns an empty string if nothing usable is left.
func swaggerTitleToDataSourceName(title string) string {
	name := invalidNameChars.ReplaceAllString(strings.ToLower(title), "-")
	if len(name) > maxDataSourceNameLen {
		name = name[:maxDataSourceNameLen]
	}
	return strings.Trim(name, "-_")
}

// swaggerToDataSource generates datasource code from an OpenAPI specification.
func swaggerToDataSource(cmd *cobra.Command, swagger *spec.Swagger, parseFormat string) error {
	ds, err := generateDataSource(cmd, swagger, parseFormat)
	if err != nil {
		return err
	}

	return writeDataSourceToFile(ds)
}

// generateDataSource builds the data source definition for an OpenAPI specification.
func generateDataSource(cmd *cobra.Command, swagger *spec.Swagger, parseFormat string) (*minderv1.DataSource, error) {
	if swagger.Info == nil {
		return nil, fmt.Errorf("info section is required in OpenAPI spec")
	}

	name := swaggerTitleToDataSourceName(swagger.Info.Title)
	if name == "" {
		return nil, fmt.Errorf("cannot derive a data source name from the title %q", swagger.Info.Title)
	}

	ds := initDataSourceStruct(name)
	drv := initDriverStruct()
	ds.Driver = &minderv1.DataSource_Rest{Rest: drv}

	// Add the OpenAPI specification to the DataSource
	basepath := swagger.BasePath
	if basepath == "" {
		return nil, fmt.Errorf("base path is required in OpenAPI spec")
	}

	// Walk the paths in order, so the output and any collision error are stable.
	seen := make(map[string]string)
	for _, path := range slices.Sorted(maps.Keys(swagger.Paths.Paths)) {
		pathItem := swagger.Paths.Paths[path]
		p, err := url.JoinPath(basepath, path)
		if err != nil {
			cmd.PrintErrf("error joining path %s and basepath %s: %v\n Skipping", path, basepath, err)
			continue
		}
		p = templateBraces.Replace(p)

		for method, op := range operations(pathItem) {
			opName := generateOpName(method, path)
			if other, ok := seen[opName]; ok {
				return nil, fmt.Errorf("%s and %s %s both map to the operation name %q", other, method, path, opName)
			}
			seen[opName] = method + " " + path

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
			if _, ok := is["required"]; !ok {
				is["required"] = make([]string, 0)
			}

			is["required"] = append(is["required"].([]string), p.Name)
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

	return is
}

func writeDataSourceToFile(ds *minderv1.DataSource) error {
	// Convert the DataSource to YAML
	dsYAML, err := protoyaml.MarshalOptions{
		Indent: 2,
	}.Marshal(ds)
	if err != nil {
		return fmt.Errorf("error marshalling DataSource to YAML: %w", err)
	}

	// Write the YAML to a file
	if _, err := os.Stdout.Write(dsYAML); err != nil {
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
