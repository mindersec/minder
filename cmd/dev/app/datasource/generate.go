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

func initDataSourceStruct(name string) (*minderv1.DataSource, *minderv1.RestDataSource) {
	drv := &minderv1.RestDataSource{
		Def: make(map[string]*minderv1.RestDataSource_Def),
	}
	return &minderv1.DataSource{
		Version: minderv1.VersionV1,
		Type:    "data-source",
		Name:    name,
		Context: &minderv1.ContextV2{},
		Driver:  &minderv1.DataSource_Rest{Rest: drv},
	}, drv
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
// Paths and methods are visited in sorted order so the output, and any collision
// error, is stable.
func swaggerToDataSource(cmd *cobra.Command, swagger *spec.Swagger, parseFormat string) error {
	if swagger.Info == nil {
		return fmt.Errorf("info section is required in OpenAPI spec")
	}

	name, err := swaggerTitleToDataSourceName(swagger.Info.Title)
	if err != nil {
		return err
	}
	ds, drv := initDataSourceStruct(name)

	// Add the OpenAPI specification to the DataSource
	basepath := swagger.BasePath
	if basepath == "" {
		// basePath is optional in Swagger 2.0
		basepath = "/"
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
				return fmt.Errorf("operations %q and %q both map to the name %q", prev, source, opName)
			}
			opSources[opName] = source
			// Create a new REST DataSource definition
			def := &minderv1.RestDataSource_Def{
				Method: method,
				Parse:  parseFormat,
			}

			is, query := paramsToInputSchema(cmd, source, op.Parameters)
			def.Endpoint = p + queryTemplate(query)

			if requiresMsgBody(method) {
				def.Body = &minderv1.RestDataSource_Def_BodyFromField{
					BodyFromField: "body",
				}

				// Add the `body` field to the input schema
				is = inputSchemaForBody(is)
			}

			pbs, err := structpb.NewStruct(is)
			if err != nil {
				return fmt.Errorf("error creating input schema: %w", err)
			}

			def.InputSchema = pbs

			// Add the operation to the DataSource
			drv.Def[opName] = def
		}
	}

	return writeDataSource(cmd.OutOrStdout(), ds)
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

// templateVarName matches a variable name allowed in a URI template (RFC 6570).
var templateVarName = regexp.MustCompile(`^(\w|%[0-9A-Fa-f]{2})+(\.(\w|%[0-9A-Fa-f]{2})+)*$`)

// queryTemplate returns the URI template expression for the query parameters.
func queryTemplate(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "{?" + strings.Join(names, ",") + "}"
}

// paramsToInputSchema returns the input schema for the parameters that the REST
// data source can send, and the names of the query parameters among them.
func paramsToInputSchema(cmd *cobra.Command, source string, params []spec.Parameter) (map[string]any, []string) {
	properties := make(map[string]any)
	// structpb only accepts []any for lists, not []string.
	var required []any
	var query []string

	for _, p := range params {
		switch p.In {
		case "body":
			// Sent through bodyFromField, see inputSchemaForBody.
			continue
		case "header":
			cmd.PrintErrf("%s: skipping header parameter %q, headers are static in a data source\n", source, p.Name)
			continue
		case "formData":
			cmd.PrintErrf("%s: skipping formData parameter %q, the REST data source cannot send it\n", source, p.Name)
			continue
		case "query":
			if !templateVarName.MatchString(p.Name) {
				cmd.PrintErrf("%s: skipping query parameter %q, not a valid URI template variable\n", source, p.Name)
				continue
			}
			query = append(query, p.Name)
		}

		// TODO: Add support for more types
		properties[p.Name] = map[string]any{"type": "string"}
		if p.Required {
			required = append(required, p.Name)
		}
	}

	if len(properties) == 0 {
		return nil, nil
	}

	is := map[string]any{"type": "object", "properties": properties}
	if required != nil {
		is["required"] = required
	}
	return is, query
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
