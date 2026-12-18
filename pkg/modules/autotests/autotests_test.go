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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/maksim-paskal/kubernetes-manager/pkg/types"
	gitlab "gitlab.com/gitlab-org/api/client-go"
)

func TestGetReleaseName(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte("release-1"))
		case "/starting":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(" no healthy upstream \n"))
		case "/long":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(strings.Repeat("x", releaseErrorBodySize*4)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	release, err := getReleaseName(t.Context(), server.URL+"/ok")
	if err != nil {
		t.Fatal(err)
	}

	if release != "release-1" {
		t.Fatalf("expected release-1, got %q", release)
	}

	tests := []struct {
		path string
		want []string
	}{
		{"/starting", []string{server.URL + "/starting", "503 Service Unavailable", `"no healthy upstream"`}},
		{"/missing", []string{server.URL + "/missing", "404 Not Found", `""`}},
	}

	for _, test := range tests {
		_, err := getReleaseName(t.Context(), server.URL+test.path)
		if err == nil {
			t.Fatalf("%s: expected error", test.path)
		}

		for _, want := range test.want {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("%s: error %q must contain %q", test.path, err, want)
			}
		}
	}

	// the body in the error is limited
	_, err = getReleaseName(t.Context(), server.URL+"/long")
	if err == nil {
		t.Fatal("expected error")
	}

	if strings.Count(err.Error(), "x") != releaseErrorBodySize {
		t.Fatalf("expected %d body bytes in the error, got %q", releaseErrorBodySize, err)
	}
}

func TestCheckRunningPipelines(t *testing.T) {
	t.Parallel()

	usual := &StartAutotestInput{Test: "smoke"}
	rerun := &StartAutotestInput{
		Test:     "smoke",
		ExtraEnv: map[string]string{envNameRerunFile + pipelineEnvSuffixFile: "<suite/>"},
	}

	// the custom run form has the AUTOTEST_XML_FILE variable too, with a path in the repository
	customXML := map[string]string{"CUSTOM_ACTION": "true", envNameRerunFile: "xml/fast.xml"}
	custom := map[string]string{"CUSTOM_ACTION": "true"}
	rerunEnv := map[string]string{"CUSTOM_ACTION": "true", envNameRerunFile: "<suite/>"}

	// rerunEnv is the only env of a rerun pipeline, the other pipelines are not reruns
	pipeline := func(test, status string, env map[string]string) *types.AutotestPipeline {
		return &types.AutotestPipeline{Test: test, Status: status, PipelineEnv: env, IsRerun: isRerunEnv(env)}
	}

	tests := []struct {
		name      string
		input     *StartAutotestInput
		pipelines []*types.AutotestPipeline
		want      error
	}{
		{"usual, no pipelines", usual, nil, nil},
		{"usual, finished pipeline", usual, []*types.AutotestPipeline{pipeline("smoke", "success", nil)}, nil},
		{"usual, running pipeline of another test", usual, []*types.AutotestPipeline{pipeline("other", "running", nil)}, nil},
		{"usual, running pipeline", usual, []*types.AutotestPipeline{pipeline("smoke", "running", nil)}, errPipelineIsRunning},
		{"usual, pending custom pipeline", usual, []*types.AutotestPipeline{pipeline("smoke", "pending", custom)}, errPipelineIsRunning},
		{"usual, running rerun", usual, []*types.AutotestPipeline{pipeline("smoke", "running", rerunEnv)}, errPipelineIsRunning},
		{"usual, just created pipeline", usual, []*types.AutotestPipeline{pipeline("smoke", "created", nil)}, errPipelineIsRunning},
		{"rerun, no pipelines", rerun, nil, nil},
		{"rerun, just created rerun", rerun, []*types.AutotestPipeline{pipeline("smoke", "created", rerunEnv)}, errRerunIsRunning},
		{"rerun, waiting rerun", rerun, []*types.AutotestPipeline{pipeline("smoke", "waiting_for_resource", rerunEnv)}, errRerunIsRunning},
		{"rerun, canceled rerun", rerun, []*types.AutotestPipeline{pipeline("smoke", "canceled", rerunEnv)}, nil},
		{"rerun, running usual pipeline", rerun, []*types.AutotestPipeline{pipeline("smoke", "running", nil)}, nil},
		{"rerun, running custom pipeline", rerun, []*types.AutotestPipeline{pipeline("smoke", "running", custom)}, nil},
		{"rerun, running custom pipeline with xml file", rerun, []*types.AutotestPipeline{pipeline("smoke", "running", customXML)}, nil},
		{"rerun, custom pipelines of both tests", rerun, []*types.AutotestPipeline{
			pipeline("smoke", "running", customXML),
			pipeline("live", "running", customXML),
		}, nil},
		{"rerun, running rerun", rerun, []*types.AutotestPipeline{pipeline("smoke", "running", rerunEnv)}, errRerunIsRunning},
		{"rerun, pending rerun after custom", rerun, []*types.AutotestPipeline{
			pipeline("smoke", "running", custom),
			pipeline("smoke", "pending", rerunEnv),
		}, errRerunIsRunning},
		{"rerun, finished rerun", rerun, []*types.AutotestPipeline{pipeline("smoke", "failed", rerunEnv)}, nil},
		{"rerun, running rerun of another test", rerun, []*types.AutotestPipeline{pipeline("other", "running", rerunEnv)}, nil},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if got := checkRunningPipelines(test.pipelines, test.input); !errors.Is(got, test.want) {
				t.Fatalf("expected %v, got %v", test.want, got)
			}
		})
	}
}

// isRerunEnv is a test helper, the test pipelines mark a rerun by the value of the xml variable.
func isRerunEnv(env map[string]string) bool {
	return env[envNameRerunFile] == "<suite/>"
}

func TestIsRerunVariable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		variable *gitlab.PipelineVariable
		want     bool
	}{
		{"rerun xml file", &gitlab.PipelineVariable{Key: envNameRerunFile, Value: "<suite/>", VariableType: gitlab.FileVariableType}, true},
		{"custom run xml path", &gitlab.PipelineVariable{Key: envNameRerunFile, Value: "xml/fast.xml", VariableType: gitlab.EnvVariableType}, false},
		{"other file variable", &gitlab.PipelineVariable{Key: "OTHER", Value: "x", VariableType: gitlab.FileVariableType}, false},
		{"other env variable", &gitlab.PipelineVariable{Key: "CUSTOM_ACTION", Value: "true", VariableType: gitlab.EnvVariableType}, false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if got := isRerunVariable(test.variable); got != test.want {
				t.Fatalf("expected %v, got %v", test.want, got)
			}
		})
	}
}
