// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"google.golang.org/protobuf/reflect/protoreflect"
	"gopkg.in/yaml.v3"

	internalds "github.com/mindersec/minder/internal/datasources"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/actions"
	"github.com/mindersec/minder/internal/engine/entities"
	"github.com/mindersec/minder/internal/engine/eval/rego"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	"github.com/mindersec/minder/internal/engine/options"
	entModels "github.com/mindersec/minder/internal/entities/models"
	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/dockerhub"
	"github.com/mindersec/minder/internal/providers/github/clients"
	"github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/providers/gitlab"
	"github.com/mindersec/minder/internal/providers/ratecache"
	provsel "github.com/mindersec/minder/internal/providers/selectors"
	"github.com/mindersec/minder/internal/providers/telemetry"
	"github.com/mindersec/minder/internal/util/jsonyaml"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
	v1datasources "github.com/mindersec/minder/pkg/datasources/v1"
	"github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/engine/selectors"
	"github.com/mindersec/minder/pkg/engine/v1/rtengine"
	entProps "github.com/mindersec/minder/pkg/entities/properties"
	"github.com/mindersec/minder/pkg/fileconvert"
	"github.com/mindersec/minder/pkg/profiles"
	"github.com/mindersec/minder/pkg/profiles/models"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// CmdTest is the root command for the rule subcommands
func CmdTest() *cobra.Command {
	testCmd := &cobra.Command{
		Use:          "test",
		Short:        "test a rule type definition",
		Long:         `The 'rule type test' subcommand allows you test a rule type definition`,
		Args:         cobra.NoArgs,
		RunE:         testCmdRun,
		SilenceUsage: true,
	}

	testCmd.Flags().String("log-level", "error", "Log Level")
	testCmd.Flags().StringP("rule-type", "r", "", "file to read rule type definition from")
	testCmd.Flags().StringP("entity", "e", "", "YAML file containing the entity to test the rule against")
	testCmd.Flags().StringP("profile", "p", "", "YAML file containing a profile to test the rule against")
	testCmd.Flags().StringP("provider", "P", "github", "The provider class to test the rule against")
	testCmd.Flags().StringP("provider-config", "c", "", "YAML file containing the provider configuration (optional)")
	testCmd.Flags().StringP("remediate-status", "", "",
		"The previous remediate status: success, failure, error, skipped, not_available or pending (optional)")
	testCmd.Flags().StringP("remediate-metadata", "", "",
		"YAML or JSON file containing the previous remediate metadata, such as {pr_number: 42} (optional)")
	testCmd.Flags().StringP("token", "t", "", "token to authenticate to the provider."+
		"Can also be set via the TEST_AUTH_TOKEN environment variable.")
	testCmd.Flags().StringArrayP("data-source", "d", []string{}, "YAML file containing the data source to test the rule with")

	if err := testCmd.MarkFlagRequired("rule-type"); err != nil {
		fmt.Fprintf(os.Stderr, "Error marking flag as required: %s\n", err)
		os.Exit(1)
	}

	if err := testCmd.MarkFlagRequired("entity"); err != nil {
		fmt.Fprintf(os.Stderr, "Error marking flag as required: %s\n", err)
		os.Exit(1)
	}

	if err := viper.BindPFlag("test.auth.token", testCmd.Flags().Lookup("token")); err != nil {
		fmt.Fprintf(os.Stderr, "Error binding flag: %s\n", err)
		os.Exit(1)
	}
	// bind environment variable
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	viper.AutomaticEnv()
	return testCmd
}

//nolint:gocyclo // this function is a cobra command and is expected to be complex
func testCmdRun(cmd *cobra.Command, _ []string) error {
	rtpath := cmd.Flag("rule-type")
	epath := cmd.Flag("entity")
	ppath := cmd.Flag("profile")
	rstatus := cmd.Flag("remediate-status")
	rMetaPath := cmd.Flag("remediate-metadata")
	token := viper.GetString("test.auth.token")
	providerclass := cmd.Flag("provider")
	providerconfig := cmd.Flag("provider-config")

	// Minder only operates on entities it has explicit credentials for, so
	// fail up front instead of with a confusing provider error later.
	if token == "" {
		return fmt.Errorf("no provider credentials: set TEST_AUTH_TOKEN or pass --token")
	}

	dataSourceFileStrings, err := cmd.Flags().GetStringArray("data-source")
	if err != nil {
		return fmt.Errorf("error getting data source files: %w", err)
	}

	dataSourceFiles, err := getDataSourceFiles(dataSourceFileStrings)
	if err != nil {
		return fmt.Errorf("error getting data source files: %w", err)
	}
	defer closeDataSourceFiles(dataSourceFiles)

	// set rego env variable for debugging
	if err := os.Setenv(rego.EnablePrintEnvVar, "true"); err != nil {
		cmd.Printf("Unable to set %s environment variable: %s\n", rego.EnablePrintEnvVar, err)
		cmd.Println("If the rule you're testing is rego-based, you will not be able to use `print` statements for debugging.")
	}

	ruletype, err := readRuleTypeFromFile(rtpath.Value.String())
	if err != nil {
		return fmt.Errorf("error reading rule type from file: %w", err)
	}

	provider := "test"
	rootProject := "00000000-0000-0000-0000-000000000002"
	ruletype.Context = &minderv1.Context{
		Provider: &provider,
		Project:  &rootProject,
	}

	ewp, err := readEntityWithPropertiesFromFile(
		epath.Value.String(), uuid.MustParse(rootProject), minderv1.EntityFromString(ruletype.Def.InEntity))
	if err != nil {
		return fmt.Errorf("error reading entity from file: %w", err)
	}

	profile, err := profiles.ReadProfileFromFile(ppath.Value.String())
	if err != nil {
		return fmt.Errorf("error reading fragment from file: %w", err)
	}

	remediateStatus, err := remediateStatusFromFlag(rstatus.Value.String())
	if err != nil {
		return err
	}

	remMetadata, err := readRemediateMetadata(rMetaPath.Value.String())
	if err != nil {
		return err
	}

	// Disable actions
	off := "off"
	profile.Alert = &off

	rules, err := profiles.GetRulesFromProfileOfType(profile, ruletype)
	if err != nil {
		return fmt.Errorf("error getting relevant fragment: %w", err)
	}
	if len(rules) == 0 {
		return fmt.Errorf("no rules found with type %s", ruletype.Name)
	}

	ctx := cmd.Context()

	// TODO: Whenever we add more Provider classes, we will need to rethink this
	prov, err := getProvider(ctx, providerclass.Value.String(), token, providerconfig.Value.String())
	if err != nil {
		return err
	}

	actionConfig := models.ActionConfiguration{
		Remediate: actionOptFromString(profile.Remediate, models.ActionOptOff),
		Alert:     actionOptFromString(profile.Alert, models.ActionOptOff),
	}

	dsRegistry, err := getDataSources(dataSourceFiles, prov)
	if err != nil {
		return fmt.Errorf("error getting data sources: %w", err)
	}

	// TODO: accomodate flags here or enable them all
	eng, err := rtengine.NewRuleTypeEngine(ctx, ruletype, prov, options.WithDataSources(dsRegistry))
	if err != nil {
		return fmt.Errorf("cannot create rule type engine: %w", err)
	}
	actionEngine, err := actions.NewRuleActions(ctx, ruletype, prov, &actionConfig)
	if err != nil {
		return fmt.Errorf("cannot create rule actions engine: %w", err)
	}

	profSel, err := getProfileSelectors(ewp.Entity.Type, profile)
	if err != nil {
		return fmt.Errorf("error creating selectors: %w", err)
	}

	// LoggerFromConfigFlags also sets zerolog's global defaults. Configure them once per command.
	logConfig := serverconfig.LoggingConfig{Level: cmd.Flag("log-level").Value.String()}
	cmd.SetContext(serverconfig.LoggerFromConfigFlags(logConfig).WithContext(ctx))

	return runEvaluationForRules(cmd, eng, ewp, profSel, remediateStatus, remMetadata, rules, actionEngine, prov)
}

// remediateStatusFromFlag returns the previous remediation status given with
// --remediate-status, skipped if none. Any other value would match no status
// in the actions engine, so the remediation would silently never run.
func remediateStatusFromFlag(s string) (db.RemediationStatusTypes, error) {
	if s == "" {
		return db.RemediationStatusTypesSkipped, nil
	}
	status := db.RemediationStatusTypes(s)
	switch status {
	case db.RemediationStatusTypesSuccess,
		db.RemediationStatusTypesFailure,
		db.RemediationStatusTypesError,
		db.RemediationStatusTypesSkipped,
		db.RemediationStatusTypesNotAvailable,
		db.RemediationStatusTypesPending:
		return status, nil
	}
	return "", fmt.Errorf("invalid --remediate-status %q: must be one of "+
		"success, failure, error, skipped, not_available or pending", s)
}

// readRemediateMetadata reads the previous remediation metadata given with
// --remediate-metadata, as YAML or JSON, and returns it as JSON. Without a
// file, or with an empty one, the metadata is {}.
func readRemediateMetadata(path string) (json.RawMessage, error) {
	if path == "" {
		return json.RawMessage("{}"), nil
	}

	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("error reading --remediate-metadata: %w", err)
	}
	defer f.Close()

	w := &bytes.Buffer{}
	// The decoder reports io.EOF, unwrapped, for a file with no YAML document.
	if err := jsonyaml.TranscodeYAMLToJSON(f, w); err != nil && err != io.EOF {
		return nil, fmt.Errorf("error reading --remediate-metadata %s: %w", path, err)
	}
	meta := bytes.TrimSpace(w.Bytes())
	if len(meta) == 0 || string(meta) == "null" {
		return json.RawMessage("{}"), nil
	}
	return meta, nil
}

func getProfileSelectors(entType minderv1.Entity, profile *minderv1.Profile) (selectors.Selection, error) {
	selectorEnv := selectors.NewEnv()

	profSel, err := selectorEnv.NewSelectionFromProfile(entType, modelSelectionFromProfileSelector(profile.Selection))
	if err != nil {
		return nil, fmt.Errorf("error creating selectors: %w", err)
	}

	return profSel, nil
}

func modelSelectionFromProfileSelector(sel []*minderv1.Profile_Selector) []models.ProfileSelector {
	modSel := make([]models.ProfileSelector, 0, len(sel))
	for _, s := range sel {
		ms := models.ProfileSelector{
			Entity:   minderv1.EntityFromString(s.Entity),
			Selector: s.Selector,
		}
		modSel = append(modSel, ms)
	}

	return modSel
}

func runEvaluationForRules(
	cmd *cobra.Command,
	eng *rtengine.RuleTypeEngine,
	ewp *entModels.EntityWithProperties,
	entitySelectors selectors.Selection,
	remediateStatus db.RemediationStatusTypes,
	remMetadata json.RawMessage,
	frags []*minderv1.Profile_Rule,
	actionEngine *actions.RuleActionsEngine,
	prov provifv1.Provider,
) error {
	ctx := cmd.Context()
	for _, frag := range frags {
		val := eng.GetRuleInstanceValidator()
		err := val.ValidateRuleDefAgainstSchema(frag.Def.AsMap())
		if err != nil {
			return fmt.Errorf("error validating rule against schema: %w", err)
		}
		cmd.Printf("Profile valid according to the JSON schema!\n")

		if err := val.ValidateParamsAgainstSchema(frag.GetParams().AsMap()); err != nil {
			return fmt.Errorf("error validating params against schema: %w", err)
		}

		rule := models.RuleFromPB(
			uuid.New(), // Actual rule type ID does not matter here
			frag,
		)

		// Create the eval status params
		evalStatus := &engif.EvalStatusParams{
			Rule: &rule,
			EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{
				RemStatus:   remediateStatus,
				RemMetadata: remMetadata,
			},
		}

		// convert to EntityInfoWrapper as that's what the engine operates on
		inf, err := entityWithPropertiesToEntityInfoWrapper(ewp, prov)
		if err != nil {
			return fmt.Errorf("error converting entity to entity info wrapper: %w", err)
		}

		// Perform rule evaluation
		evalErr := selectAndEval(ctx, eng, inf, ewp, evalStatus, entitySelectors)
		evalStatus.SetEvalErr(evalErr)

		// Perform the actions, if any
		evalStatus.SetActionsErr(ctx, actionEngine.DoActions(ctx, inf.Entity, evalStatus))

		remErr := evalStatus.GetActionsErr().RemediateErr
		if errors.IsActionFatalError(remErr) {
			if evalStatus.GetEvalErr() != nil {
				return fmt.Errorf("error evaluating rule type: %w (remediation also failed: %w)",
					evalStatus.GetEvalErr(), remErr)
			}
			return fmt.Errorf("remediation failed with fatal error: %w", remErr)
		}

		if evalStatus.GetEvalErr() != nil {
			return fmt.Errorf("error evaluating rule type: %w", evalStatus.GetEvalErr())
		}

		cmd.Printf("The rule type is valid and the entity conforms to it\n")
	}

	return nil
}

func selectAndEval(
	ctx context.Context,
	eng *rtengine.RuleTypeEngine,
	inf *entities.EntityInfoWrapper,
	ewp *entModels.EntityWithProperties,
	evalStatus *engif.EvalStatusParams,
	profileSelectors selectors.Selection,
) error {
	selEnt := provsel.EntityToSelectorEntity(ctx, nil, inf.Type, ewp)
	if selEnt == nil {
		return fmt.Errorf("error converting entity to selector entity")
	}

	selected, matchedSelector, err := profileSelectors.Select(selEnt)
	if err != nil {
		return fmt.Errorf("error selecting entity: %w", err)
	}

	if !selected {
		return errors.NewErrEvaluationSkipped("entity not selected by selector %s", matchedSelector)
	}

	res, evalErr := eng.Eval(ctx, inf.Entity, evalStatus.GetRule().Def, evalStatus.GetRule().Params, evalStatus)
	evalStatus.SetEvalResult(res)
	return evalErr
}

// readRuleTypeFromFile reads a rule type from a YAML, JSON or Rego file.
func readRuleTypeFromFile(fpath string) (*minderv1.RuleType, error) {
	// Rego files are decoded the same way `minder ruletype create` decodes them.
	// The extension check is case-insensitive, like fileconvert.DecoderForFile.
	if strings.EqualFold(filepath.Ext(fpath), ".rego") {
		decoder, closer := fileconvert.DecoderForFile(nil, fpath)
		if decoder == nil {
			return nil, fmt.Errorf("error opening file: %s", fpath)
		}
		defer closer.Close()

		rt, err := fileconvert.ReadResourceTyped[*minderv1.RuleType](decoder)
		if err != nil {
			return nil, fmt.Errorf("error parsing rule type: %w", err)
		}
		return rt, nil
	}

	f, err := os.Open(filepath.Clean(fpath))
	if err != nil {
		return nil, fmt.Errorf("error opening file: %w", err)
	}
	defer f.Close()

	rt := &minderv1.RuleType{}
	err = minderv1.ParseResource(f, rt)
	if err != nil {
		return nil, fmt.Errorf("error parsing rule type: %w", err)
	}

	return rt, nil
}

func readEntityWithPropertiesFromFile(
	fpath string, projectID uuid.UUID, entType minderv1.Entity,
) (*entModels.EntityWithProperties, error) {
	f, err := os.Open(filepath.Clean(fpath))
	if err != nil {
		return nil, fmt.Errorf("error opening file: %w", err)
	}
	defer f.Close()

	// We transcode to JSON so we can decode it straight to the protobuf structure
	w := &bytes.Buffer{}
	if err := jsonyaml.TranscodeYAMLToJSON(f, w); err != nil {
		return nil, fmt.Errorf("error converting yaml to json: %w", err)
	}

	var propertiesMap map[string]any
	err = json.Unmarshal(w.Bytes(), &propertiesMap)
	if err != nil {
		return nil, fmt.Errorf("error decoding json: %w", err)
	}

	props := entProps.NewProperties(propertiesMap)

	return &entModels.EntityWithProperties{
		Entity: entModels.EntityInstance{
			ID:         uuid.New(),
			Type:       entType,
			Name:       props.GetProperty(entProps.PropertyName).GetString(),
			ProviderID: uuid.Nil,
			ProjectID:  projectID,
		},
		Properties: props,
	}, nil
}

func entityWithPropertiesToEntityInfoWrapper(
	ewp *entModels.EntityWithProperties,
	prov provifv1.Provider,
) (*entities.EntityInfoWrapper, error) {
	var ent protoreflect.ProtoMessage
	var err error

	if !prov.SupportsEntity(ewp.Entity.Type) {
		return nil, fmt.Errorf("provider does not support entity type: %s", ewp.Entity.Type)
	}

	ent, err = prov.PropertiesToProtoMessage(ewp.Entity.Type, ewp.Properties)
	if err != nil {
		return nil, fmt.Errorf("error converting properties to entity: %w", err)
	}

	return &entities.EntityInfoWrapper{
		Entity:      ent,
		Type:        ewp.Entity.Type,
		ExecutionID: &uuid.Nil,
	}, nil
}

func getProvider(ctx context.Context, pstr string, token string, providerConfigFile string) (provifv1.Provider, error) {
	cfgbytes, err := readProviderConfig(providerConfigFile)
	if err != nil {
		return nil, fmt.Errorf("error reading provider config: %w", err)
	}

	switch pstr {
	case "github":
		// A personal token should act as its owner, so use the OAuth client.
		// The GitHub App client always reports itself as "<app>[bot]".
		if token != "" {
			// We no longer support configuring the GitHub endpoint via provider config, but
			// accept that configuration for rttst usage.
			retiredProviderCfg := struct {
				Github struct {
					Endpoint string
				}
			}{}
			if len(cfgbytes) > 0 {
				err = yaml.Unmarshal(cfgbytes, &retiredProviderCfg)
				if err != nil {
					return nil, fmt.Errorf("error parsing github provider config: %w", err)
				}
			}
			client, err := clients.NewRestClient(
				&minderv1.GitHubProviderConfig{},
				&serverconfig.ProviderConfig{},
				&serverconfig.WebhookConfig{},
				&ratecache.NoopRestClientCache{},
				credentials.NewGitHubTokenCredential(token),
				clients.NewGitHubClientFactory(telemetry.NewNoopMetrics()),
				properties.NewPropertyFetcherFactory(),
				"",
			)
			if err != nil {
				return nil, fmt.Errorf("error instantiating github provider: %w", err)
			}
			if retiredProviderCfg.Github.Endpoint != "" {
				baseURL, err := url.Parse(retiredProviderCfg.Github.Endpoint)
				if err != nil {
					return nil, err
				}
				client.TestAccessToClient().BaseURL = baseURL
			}
			return client, nil
		}

		client, err := clients.NewGitHubAppProvider(
			&minderv1.GitHubAppProviderConfig{},
			&serverconfig.ProviderConfig{
				GitHubApp: &serverconfig.GitHubAppConfig{AppName: "test"},
			},
			&serverconfig.WebhookConfig{},
			&ratecache.NoopRestClientCache{},
			credentials.NewGitHubTokenCredential(token),
			nil,
			clients.NewGitHubClientFactory(telemetry.NewNoopMetrics()),
			properties.NewPropertyFetcherFactory(),
			false,
		)
		if err != nil {
			return nil, fmt.Errorf("error instantiating github provider: %w", err)
		}

		return client, nil
	case "dockerhub":
		// read provider config
		cfg, err := dockerhub.ParseV1Config(cfgbytes)
		if err != nil {
			return nil, fmt.Errorf("error parsing dockerhub provider config: %w", err)
		}

		client, err := dockerhub.New(credentials.NewOAuth2TokenCredential(token), cfg)
		if err != nil {
			return nil, fmt.Errorf("error instantiating dockerhub provider: %w", err)
		}

		return client, nil
	case "gitlab":
		// read provider config
		cfg, err := gitlab.ParseV1Config(cfgbytes)
		if err != nil {
			return nil, fmt.Errorf("error parsing gitlab provider config: %w", err)
		}

		// We may pass a "fake" webhook URL here as it is not used in the test
		client, err := gitlab.New(ctx, credentials.NewGitLabTokenCredential(token), cfg, "fake", "fake", serverconfig.GitConfig{})
		if err != nil {
			return nil, fmt.Errorf("error instantiating gitlab provider: %w", err)
		}
		return client, nil
	default:
		return nil, fmt.Errorf("unknown or unsupported provider: %s", pstr)
	}
}

func readProviderConfig(fpath string) ([]byte, error) {
	if fpath == "" {
		return []byte{}, nil
	}

	f, err := os.Open(filepath.Clean(fpath))
	if err != nil {
		return nil, fmt.Errorf("error opening file: %w", err)
	}
	defer f.Close()

	w := &bytes.Buffer{}
	if err := jsonyaml.TranscodeYAMLToJSON(f, w); err != nil {
		return nil, fmt.Errorf("error converting yaml to json: %w", err)
	}

	return w.Bytes(), nil
}

func actionOptFromString(s *string, defAction models.ActionOpt) models.ActionOpt {
	actionOptMap := map[string]models.ActionOpt{
		"on":      models.ActionOptOn,
		"off":     models.ActionOptOff,
		"dry_run": models.ActionOptDryRun,
	}

	if s == nil {
		return defAction
	}

	if v, ok := actionOptMap[*s]; ok {
		return v
	}

	return models.ActionOptUnknown
}

func getDataSources(readers []*os.File, provider provifv1.Provider) (*v1datasources.DataSourceRegistry, error) {
	reg := v1datasources.NewDataSourceRegistry()
	for _, r := range readers {
		fname := r.Name()
		ds := &minderv1.DataSource{}
		if err := minderv1.ParseResourceProto(r, ds); err != nil {
			return nil, fmt.Errorf("error parsing data source %s: %w", fname, err)
		}

		if err := ds.Validate(); err != nil {
			return nil, fmt.Errorf("error validating data source %s: %w", fname, err)
		}

		intds, err := internalds.BuildFromProtobuf(ds, provider)
		if err != nil {
			return nil, fmt.Errorf("error building data source %s: %w", fname, err)
		}

		if err := reg.RegisterDataSource(ds.GetName(), intds); err != nil {
			return nil, fmt.Errorf("error registering data source %s: %w", fname, err)
		}
	}

	return reg, nil
}

func getDataSourceFiles(files []string) ([]*os.File, error) {
	dataSourceFiles := make([]*os.File, 0, len(files))
	for _, f := range files {
		file, err := os.Open(filepath.Clean(f))
		if err != nil {
			closeDataSourceFiles(dataSourceFiles)
			return nil, fmt.Errorf("error opening file: %w", err)
		}
		dataSourceFiles = append(dataSourceFiles, file)
	}
	return dataSourceFiles, nil
}

func closeDataSourceFiles(files []*os.File) {
	for _, file := range files {
		_ = file.Close()
	}
}
