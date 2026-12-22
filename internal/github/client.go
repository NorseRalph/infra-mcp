// Package github reads GitHub Actions results for infra-mcp using the REST
// API. It only issues GET requests.
package github

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxLogBytes  = 20 << 20 // stop reading a job log after 20 MiB
	maxLineRunes = 400
	maxJSONBytes = 5 << 20
)

// Client is a minimal, read-only GitHub Actions client.
type Client struct {
	BaseURL string // https://api.github.com, or a GitHub Enterprise / test URL
	Token   string // optional; a fine-grained token with Actions: read is enough
	HTTP    *http.Client
}

// NewClient returns a client with sane timeouts.
func NewClient(baseURL, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTP:    &http.Client{Timeout: 30 * time.Second, CheckRedirect: stripAuthOnHostChange},
	}
}

// FailedJob is a job that failed in a run, with its failed steps and the
// redacted end of its log.
type FailedJob struct {
	Name        string   `json:"name"`
	URL         string   `json:"url"`
	FailedSteps []string `json:"failed_steps"`
	LogTail     string   `json:"log_tail,omitempty" jsonschema:"last lines of the job log, timestamps stripped, credentials redacted"`
	LogError    string   `json:"log_error,omitempty"`
}

// FailedRun is one failed workflow run.
type FailedRun struct {
	ID         int64       `json:"id"`
	Workflow   string      `json:"workflow"`
	Title      string      `json:"title"`
	Branch     string      `json:"branch"`
	Event      string      `json:"event"`
	Commit     string      `json:"commit"`
	URL        string      `json:"url"`
	CreatedAt  time.Time   `json:"created_at"`
	FailedJobs []FailedJob `json:"failed_jobs"`
}

// FailedRuns returns the most recent failed runs for owner/repo, newest first.
func (c *Client) FailedRuns(ctx context.Context, owner, repo, branch string, limit, logLines int) ([]FailedRun, error) {
	q := url.Values{"status": {"failure"}, "per_page": {fmt.Sprint(limit)}}
	if branch != "" {
		q.Set("branch", branch)
	}
	var runs struct {
		WorkflowRuns []struct {
			ID           int64     `json:"id"`
			Name         string    `json:"name"`
			DisplayTitle string    `json:"display_title"`
			HeadBranch   string    `json:"head_branch"`
			HeadSHA      string    `json:"head_sha"`
			Event        string    `json:"event"`
			HTMLURL      string    `json:"html_url"`
			CreatedAt    time.Time `json:"created_at"`
		} `json:"workflow_runs"`
	}
	if err := c.getJSON(ctx, fmt.Sprintf("/repos/%s/%s/actions/runs?%s", owner, repo, q.Encode()), &runs); err != nil {
		return nil, err
	}

	out := make([]FailedRun, 0, len(runs.WorkflowRuns))
	for _, r := range runs.WorkflowRuns {
		jobs, err := c.failedJobs(ctx, owner, repo, r.ID, logLines)
		if err != nil {
			return nil, err
		}
		out = append(out, FailedRun{
			ID: r.ID, Workflow: r.Name, Title: truncate(r.DisplayTitle, 200), Branch: r.HeadBranch,
			Event: r.Event, Commit: shortSHA(r.HeadSHA), URL: r.HTMLURL, CreatedAt: r.CreatedAt, FailedJobs: jobs,
		})
	}
	return out, nil
}

func (c *Client) failedJobs(ctx context.Context, owner, repo string, runID int64, logLines int) ([]FailedJob, error) {
	var jobs struct {
		Jobs []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
			Steps      []struct {
				Name       string `json:"name"`
				Conclusion string `json:"conclusion"`
			} `json:"steps"`
		} `json:"jobs"`
	}
	// filter=latest: only the most recent attempt of each job (re-runs).
	if err := c.getJSON(ctx, fmt.Sprintf("/repos/%s/%s/actions/runs/%d/jobs?filter=latest&per_page=100", owner, repo, runID), &jobs); err != nil {
		return nil, err
	}
	out := []FailedJob{}
	for _, j := range jobs.Jobs {
		if j.Conclusion != "failure" && j.Conclusion != "timed_out" {
			continue
		}
		fj := FailedJob{Name: j.Name, URL: j.HTMLURL, FailedSteps: []string{}}
		for _, s := range j.Steps {
			if s.Conclusion == "failure" || s.Conclusion == "timed_out" {
				fj.FailedSteps = append(fj.FailedSteps, s.Name)
			}
		}
		if logLines > 0 {
			tail, err := c.logTail(ctx, owner, repo, j.ID, logLines)
			if err != nil {
				// One unreadable log (expired, no permission) should not hide
				// the rest of the answer.
				fj.LogError = err.Error()
			}
			fj.LogTail = tail
		}
		out = append(out, fj)
	}
	return out, nil
}

// logTail downloads a job log and keeps only its last n lines, cleaned and
// redacted.
func (c *Client) logTail(ctx context.Context, owner, repo string, jobID int64, n int) (string, error) {
	resp, err := c.get(ctx, fmt.Sprintf("/repos/%s/%s/actions/jobs/%d/logs", owner, repo, jobID))
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	ring := make([]string, n)
	count := 0
	sc := bufio.NewScanner(io.LimitReader(resp.Body, maxLogBytes))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		ring[count%n] = sc.Text()
		count++
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("read log: %w", err)
	}
	start := 0
	if count > n {
		start = count - n
	}
	lines := make([]string, 0, n)
	for i := start; i < count; i++ {
		lines = append(lines, truncate(cleanLine(ring[i%n]), maxLineRunes))
	}
	// Redact the joined text so multi-line secrets (private keys) are caught.
	return Redact(strings.Join(lines, "\n")), nil
}

func (c *Client) getJSON(ctx context.Context, path string, v any) error {
	resp, err := c.get(ctx, path)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBytes)).Decode(v); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

func (c *Client) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "infra-mcp")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		hint := ""
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			hint = " (check GITHUB_TOKEN: it needs Actions: read and Metadata: read on this repo; logs need a token even for public repos)"
		}
		return nil, fmt.Errorf("GET %s: %s%s: %s", path, resp.Status, hint, Redact(strings.TrimSpace(string(body))))
	}
	return resp, nil
}

// stripAuthOnHostChange removes the token when a redirect leaves the API
// host. Job logs redirect to blob storage, which needs no token. Go's default
// only strips it when the hostname changes and ignores the port; this check
// compares host:port and does not rely on that default.
func stripAuthOnHostChange(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return fmt.Errorf("stopped after %d redirects", len(via))
	}
	if req.URL.Host != via[0].URL.Host {
		req.Header.Del("Authorization")
	}
	return nil
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
