/*
Copyright paskal.maksim@gmail.com
Licensed under the Apache License, Version 2.0 (the "License")
you may not use this file except in compliance with the License.
You may obtain a copy of the License at
http://www.apache.org/licenses/LICENSE-2.0
Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/
package autotests

import (
	"context"
	"crypto/tls"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/maksim-paskal/kubernetes-manager/pkg/api"
	"github.com/maksim-paskal/kubernetes-manager/pkg/client"
	"github.com/maksim-paskal/kubernetes-manager/pkg/config"
	"github.com/maksim-paskal/kubernetes-manager/pkg/telemetry"
	"github.com/maksim-paskal/kubernetes-manager/pkg/types"
	"github.com/maksim-paskal/kubernetes-manager/pkg/user"
	"github.com/maksim-paskal/kubernetes-manager/pkg/utils"
	"github.com/pkg/errors"
	gitlab "gitlab.com/gitlab-org/api/client-go"
)

type (
	Action struct {
		Name string
		Test string
	}
	Details struct {
		types.AutotestDetails

		CustomAction *config.AutotestCustomAction
	}
)

const (
	envNameTest      string = "TEST"
	envNameOwner     string = "OWNER"
	envNameRelease   string = "RELEASE"
	envNameNamespace string = "TEST_NAMESPACE"
	// set only by the "rerun failed tests" action, the file with the tests to run.
	envNameRerunFile string = "AUTOTEST_XML_FILE"

	pipelineStatusSuccess string = "success"
	pipelineStatusRunning string = "running"
	pipelineStatusPending string = "pending"

	pipelineEnvSuffixFile string = "@FILE"
)

var (
	errNotFound          = errors.New("for this environment autotests is not configured")
	errPipelineIsRunning = errors.New("you must stop the current pipeline before starting a new one")
	errRerunIsRunning    = errors.New("rerun of failed tests is already running or waiting to start, you must stop it before starting a new one")
)

const (
	gitlabListPerPage             = 100
	defaultGetAutotestDetailsSize = 10

	// max size of the release response body that is added to the error message.
	releaseErrorBodySize = 256
)

func (d *Details) Normalize(a *config.Autotest) error {
	if d.CustomAction.ProjectID == 0 {
		d.CustomAction.ProjectID = a.ProjectID
	}

	return nil
}

func toAutotestActions(actions []*config.AutotestAction) []*types.AutotestAction {
	result := make([]*types.AutotestAction, len(actions))

	for i, action := range actions {
		result[i] = &types.AutotestAction{
			Name:    action.Name,
			Test:    action.Test,
			Release: action.Release,
			Ref:     action.Ref,
		}
	}

	return result
}

func GetAutotestDetails(ctx context.Context, environment *api.Environment, size int) (*Details, error) {
	ctx, span := telemetry.Start(ctx, "autotests.GetAutotestDetails")
	defer span.End()

	autotestConfig := config.Get().GetAutotestByID(environment.ID)

	if autotestConfig == nil {
		return nil, errNotFound
	}

	result := Details{
		Pipelines:     []*types.AutotestPipeline{},
		LastPipelines: []*types.AutotestPipeline{},
		CustomAction:  autotestConfig.CustomAction.DeepCopy(),
		Actions:       toAutotestActions(autotestConfig.Actions),
	}

	// add defaults values if not set
	if err := result.Normalize(autotestConfig); err != nil {
		return nil, errors.Wrap(err, "error normalizing")
	}

	gitlabClient := client.GetGitlabClient()

	pipelines, _, err := gitlabClient.Pipelines.ListProjectPipelines(
		autotestConfig.ProjectID,
		&gitlab.ListProjectPipelinesOptions{
			PerPage: gitlabListPerPage,
		},
		gitlab.WithContext(ctx),
	)
	if err != nil {
		return nil, errors.Wrap(err, "error getting pipelines")
	}

	testTypes := make(map[string]bool)

	// add all valid test types for this config
	for _, action := range autotestConfig.Actions {
		testTypes[action.Test] = true
	}

	for _, pipeline := range pipelines {
		if size > 0 && len(result.Pipelines) >= size {
			// show more button in UI
			if len(result.Pipelines) < len(pipelines) {
				result.HasMorePipelines = true
			}

			break
		}

		pipelineDuration := pipeline.UpdatedAt.Sub(*pipeline.CreatedAt)

		item := &types.AutotestPipeline{
			PipelineID:           strconv.FormatInt(pipeline.ID, 10),
			CommitShortSHA:       pipeline.SHA[:8],
			Status:               pipeline.Status,
			PipelineURL:          pipeline.WebURL,
			PipelineRef:          pipeline.Ref,
			PipelineCreated:      utils.TimeToString(*pipeline.CreatedAt),
			PipelineCreatedHuman: utils.HumanizeDuration(utils.HumanizeDurationShort, time.Since(*pipeline.CreatedAt)),
			PipelineEnv:          make(map[string]string),
			PipelineDuration:     utils.HumanizeDuration(utils.HumanizeDurationShort, pipelineDuration),
		}

		pipelineVariables, err := api.GetCachedGitlabPipelineVariables(ctx,
			strconv.Itoa(autotestConfig.ProjectID),
			pipeline.ID,
		)
		if err != nil {
			return nil, errors.Wrap(err, "error getting pipeline variables")
		}

		for _, pipelineVariable := range pipelineVariables {
			item.PipelineEnv[pipelineVariable.Key] = pipelineVariable.Value

			if isRerunVariable(pipelineVariable) {
				item.IsRerun = true
			}

			switch pipelineVariable.Key {
			case envNameTest:
				item.Test = pipelineVariable.Value
			case envNameOwner:
				item.PipelineOwner = pipelineVariable.Value
			case envNameRelease:
				item.PipelineRelease = pipelineVariable.Value
			case envNameNamespace:
				item.TestNamespace = pipelineVariable.Value
			}
		}

		// ignore pipelines with another namespace
		if autotestConfig.FilterByNamespace && item.TestNamespace != environment.Namespace {
			continue
		}

		// test type not found in config move to next pipeline
		if _, ok := testTypes[item.Test]; !ok {
			continue
		}

		resultURL, err := utils.GetTemplatedResult(ctx, autotestConfig.ReportURL, item)
		if err != nil {
			return nil, errors.Wrap(err, "error getting result url")
		}

		item.ResultURL = string(resultURL)

		progressURL, err := utils.GetTemplatedResult(ctx, autotestConfig.ProgressURL, item)
		if err != nil {
			return nil, errors.Wrap(err, "error getting progress url")
		}

		item.ProgressURL = string(progressURL)

		result.Pipelines = append(result.Pipelines, item)
	}

	result.LastPipelines = make([]*types.AutotestPipeline, 0)

	// search last pipelines for action types
	for _, action := range autotestConfig.Actions {
		for _, pipeline := range result.Pipelines {
			// Igore custom pipelines from total score
			if pipeline.PipelineEnv["CUSTOM_ACTION"] == "true" {
				continue
			}

			if pipeline.Test == action.Test && (pipeline.Status == pipelineStatusSuccess || pipeline.Status == pipelineStatusRunning) {
				result.LastPipelines = append(result.LastPipelines, pipeline)

				break
			}
		}
	}

	return &result, nil
}

type StartAutotestInput struct {
	types.StartAutotestInput

	environment *api.Environment
}

func (s *StartAutotestInput) Validate(ctx context.Context) error {
	ctx, span := telemetry.Start(ctx, "autotests.Validate")
	defer span.End()

	if len(s.Test) == 0 {
		return errors.New("test type is empty")
	}

	if len(user.Get(ctx).Name) == 0 {
		return errors.New("user is empty")
	}

	if s.environment == nil {
		return errors.New("environment is empty")
	}

	return nil
}

func (s *StartAutotestInput) SetEnvironment(environment *api.Environment) {
	s.environment = environment
}

func StartAutotest(ctx context.Context, input *StartAutotestInput) error {
	ctx, span := telemetry.Start(ctx, "api.StartAutotest")
	defer span.End()

	if err := input.Validate(ctx); err != nil {
		return errors.Wrap(err, "error validating input")
	}

	autotestConfig := config.Get().GetAutotestByID(input.environment.ID)

	if autotestConfig == nil {
		return errNotFound
	}

	action := autotestConfig.GetActionByTest(input.Test)

	if action == nil {
		return errNotFound
	}

	if len(input.Ref) == 0 {
		input.Ref = action.Ref
	}

	// check for pending pipelines
	if !input.Force {
		details, err := GetAutotestDetails(ctx, input.environment, defaultGetAutotestDetailsSize)
		if err != nil {
			return errors.Wrap(err, "error getting environment details")
		}

		if err := checkRunningPipelines(details.Pipelines, input); err != nil {
			return err
		}
	}

	pipelineEnv := map[string]string{
		envNameTest:      input.Test,
		envNameOwner:     user.Get(ctx).Name,
		envNameNamespace: input.environment.Namespace,
	}

	if len(action.Release) > 0 {
		releaseURL, err := utils.GetTemplatedResult(ctx, action.Release, input.environment)
		if err != nil {
			return errors.Wrap(err, "error getting release url")
		}

		release, err := getReleaseName(ctx, string(releaseURL))
		if err != nil {
			return errors.Wrap(err, "error getting release name")
		}

		pipelineEnv[envNameRelease] = release
	}

	// add extra env
	maps.Copy(pipelineEnv, input.ExtraEnv)

	gitlabClient := client.GetGitlabClient()

	variables := make([]*gitlab.PipelineVariableOptions, 0)

	for key, value := range pipelineEnv {
		if len(value) == 0 {
			return errors.Errorf("env %s is empty", key)
		}

		variable := &gitlab.PipelineVariableOptions{
			Key:          new(key),
			Value:        new(value),
			VariableType: new(gitlab.EnvVariableType),
		}

		// for scenarios with @FILE in the end of key
		// we need to set the variable type to file
		// and remove @FILE from the key
		// example: TEST@FILE
		// will be converted to TEST
		// and variable type will be set to file
		if before, ok := strings.CutSuffix(key, pipelineEnvSuffixFile); ok {
			variable.Key = new(before)
			variable.VariableType = new(gitlab.FileVariableType)
		}

		variables = append(variables, variable)
	}

	_, _, err := gitlabClient.Pipelines.CreatePipeline(
		autotestConfig.ProjectID,
		&gitlab.CreatePipelineOptions{
			Ref:       &input.Ref,
			Variables: &variables,
		},
		gitlab.WithContext(ctx),
	)
	if err != nil {
		return errors.Wrap(err, "can not create pipeline")
	}

	return nil
}

// isRerun returns true for the "rerun failed tests" action.
func (s *StartAutotestInput) isRerun() bool {
	_, ok := s.ExtraEnv[envNameRerunFile+pipelineEnvSuffixFile]

	return ok
}

// isPipelineActive returns true for a not finished pipeline,
// a just created pipeline is not running or pending yet, but already takes a place.
// isRerunVariable reports whether the pipeline variable marks a rerun of failed tests.
//
// A rerun sends the test suite xml as a file variable, but the custom run form has the same variable
// name with a path to the xml in the repository (for example xml/fast.xml) as a usual env variable,
// so the variable type must be checked, not only the name.
func isRerunVariable(variable *gitlab.PipelineVariable) bool {
	return variable.Key == envNameRerunFile && variable.VariableType == gitlab.FileVariableType
}

func isPipelineActive(pipeline *types.AutotestPipeline) bool {
	switch pipeline.Status {
	case "created", "waiting_for_resource", "preparing", "scheduled", pipelineStatusPending, pipelineStatusRunning:
		return true
	default:
		return false
	}
}

// checkRunningPipelines returns an error if the new pipeline can not be started now.
//
// A usual pipeline is blocked by any active pipeline of the same test.
// A rerun of failed tests is allowed to run next to other pipelines of the same test (for example
// a custom run), but only one rerun at a time, to not overload the cluster.
func checkRunningPipelines(pipelines []*types.AutotestPipeline, input *StartAutotestInput) error {
	rerun := input.isRerun()

	for _, pipeline := range pipelines {
		if pipeline.Test != input.Test || !isPipelineActive(pipeline) {
			continue
		}

		if !rerun {
			return errPipelineIsRunning
		}

		if pipeline.IsRerun {
			return errRerunIsRunning
		}
	}

	return nil
}

func getReleaseName(ctx context.Context, url string) (string, error) {
	ctx, span := telemetry.Start(ctx, "api.getReleaseName")
	defer span.End()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", errors.Wrap(err, "error creating request")
	}

	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true, //nolint:gosec
			},
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", errors.Wrap(err, "error making request")
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// the start of the body usually tells why the release is not available
		body, _ := io.ReadAll(io.LimitReader(resp.Body, releaseErrorBodySize))

		return "", errors.Errorf("release url %s returned status %s: %q", url, resp.Status, strings.TrimSpace(string(body)))
	}

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", errors.Wrap(err, "error reading response body")
	}

	return string(b), nil
}

type StopAutotestInput struct {
	environment *api.Environment
	PipelineID  string
}

func (s *StopAutotestInput) SetEnvironment(environment *api.Environment) {
	s.environment = environment
}

func (s *StopAutotestInput) Validate() error {
	if s.environment == nil {
		return errors.New("environment is empty")
	}

	if len(s.PipelineID) == 0 {
		return errors.New("pipeline id is empty")
	}

	return nil
}

func StopAutotest(ctx context.Context, input *StopAutotestInput) error {
	if err := input.Validate(); err != nil {
		return errors.Wrap(err, "error validating input")
	}

	autotestConfig := config.Get().GetAutotestByID(input.environment.ID)

	if autotestConfig == nil {
		return errNotFound
	}

	gitlabClient := client.GetGitlabClient()

	pipelineID, err := strconv.ParseInt(input.PipelineID, 10, 64)
	if err != nil {
		return errors.Wrap(err, "error converting pipeline id to int")
	}

	_, _, err = gitlabClient.Pipelines.CancelPipelineBuild(
		autotestConfig.ProjectID,
		pipelineID,
		gitlab.WithContext(ctx),
	)
	if err != nil {
		return errors.Wrap(err, "error cancelling pipeline")
	}

	jobs, _, err := gitlabClient.Jobs.ListPipelineJobs(
		autotestConfig.ProjectID,
		pipelineID,
		&gitlab.ListJobsOptions{
			PerPage: gitlabListPerPage,
		},
		gitlab.WithContext(ctx),
	)
	if err != nil {
		return errors.Wrap(err, "error getting pipeline jobs")
	}

	for _, job := range jobs {
		if job.Name == config.GetEnvDefault("AUTOTEST_POST_STOP_JOB_NAME", "scaledown_hard") {
			_, _, err = gitlabClient.Jobs.PlayJob(
				autotestConfig.ProjectID,
				job.ID,
				&gitlab.PlayJobOptions{},
				gitlab.WithContext(ctx),
			)
			if err != nil {
				return errors.Wrap(err, "error playing pipeline job")
			}
		}
	}

	return nil
}
