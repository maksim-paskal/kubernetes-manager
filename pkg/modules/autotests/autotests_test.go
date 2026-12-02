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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
