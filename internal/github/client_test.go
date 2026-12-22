package github

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const fakeToken = "test-token-not-real"

// fakeGitHub serves just enough of the Actions API. Job logs redirect to a
// second server, like GitHub's real log storage, so we can check that the
// token is not forwarded across hosts.
func fakeGitHub(t *testing.T) (api *httptest.Server, logHostSawAuth *bool) {
	t.Helper()
	sawAuth := false
	logs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			sawAuth = true
		}
		var b strings.Builder
		for i := 1; i <= 100; i++ {
			fmt.Fprintf(&b, "2026-12-22T10:00:%02d.0000000Z line %d\n", i%60, i)
		}
		b.WriteString("2026-12-22T10:01:40.0000000Z export GH_TOKEN=ghp_aBcDeFgHiJkLmNoPqRsTuVwXyZ0123456789\n") //nolint:gosec // fake
		b.WriteString("2026-12-22T10:01:41.0000000Z --- FAIL: TestClassify (0.00s)\n")
		b.WriteString("2026-12-22T10:01:42.0000000Z ##[error]Process completed with exit code 1.\n")
		_, _ = w.Write([]byte(b.String()))
	}))
	t.Cleanup(logs.Close)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/app/actions/runs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("status") != "failure" {
			t.Errorf("runs query = %s, want status=failure", r.URL.RawQuery)
		}
		_, _ = fmt.Fprint(w, `{"workflow_runs":[{"id":7,"name":"CI","display_title":"feat: add thing","head_branch":"main",
			"head_sha":"0123456789abcdef","event":"push","html_url":"https://github.com/acme/app/actions/runs/7",
			"created_at":"2026-12-22T10:00:00Z"}]}`)
	})
	mux.HandleFunc("GET /repos/acme/app/actions/runs/7/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"jobs":[
			{"id":1,"name":"lint","conclusion":"success","steps":[]},
			{"id":2,"name":"test","conclusion":"failure","html_url":"https://github.com/acme/app/actions/runs/7/job/2",
			 "steps":[{"name":"Checkout","conclusion":"success"},{"name":"Test (race detector)","conclusion":"failure"},{"name":"Build","conclusion":"skipped"}]}]}`)
	})
	mux.HandleFunc("GET /repos/acme/app/actions/jobs/2/logs", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fakeToken {
			http.Error(w, "need auth", http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, logs.URL+"/blob", http.StatusFound)
	})
	api = httptest.NewServer(mux)
	t.Cleanup(api.Close)
	return api, &sawAuth
}

func TestFailedRuns(t *testing.T) {
	api, logHostSawAuth := fakeGitHub(t)
	c := NewClient(api.URL, fakeToken)

	runs, err := c.FailedRuns(context.Background(), "acme", "app", "", 3, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].Commit != "0123456" || len(runs[0].FailedJobs) != 1 {
		t.Fatalf("unexpected runs: %+v", runs)
	}
	job := runs[0].FailedJobs[0]
	if job.Name != "test" || len(job.FailedSteps) != 1 || job.FailedSteps[0] != "Test (race detector)" {
		t.Errorf("job = %+v", job)
	}

	lines := strings.Split(job.LogTail, "\n")
	if len(lines) != 5 || lines[len(lines)-1] != "##[error]Process completed with exit code 1." {
		t.Errorf("log tail = %q, want last 5 lines without timestamps", job.LogTail)
	}
	if strings.Contains(job.LogTail, "ghp_") {
		t.Errorf("token leaked into log tail: %q", job.LogTail)
	}
	if *logHostSawAuth {
		t.Error("Authorization header was forwarded to the log storage host on redirect")
	}
}

func TestFailedRunsBadTokenGivesHint(t *testing.T) {
	api, _ := fakeGitHub(t)
	runs, err := NewClient(api.URL, "").FailedRuns(context.Background(), "acme", "app", "", 3, 5)
	if err != nil {
		t.Fatal(err)
	}
	// Run list works without a token; the log fails but does not hide the run.
	job := runs[0].FailedJobs[0]
	if job.LogTail != "" || !strings.Contains(job.LogError, "GITHUB_TOKEN") {
		t.Errorf("want a log_error hint about GITHUB_TOKEN, got %+v", job)
	}
}
