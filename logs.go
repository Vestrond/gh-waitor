package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var (
	logStampRe = regexp.MustCompile(`^\x{feff}?\d{4}-\d\d-\d\dT[\d:.]+Z ?`)
	ansiRe     = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
)

const (
	maxLogJobs = 5   // failed jobs whose log is fetched
	maxLogLine = 400 // characters kept per log line
)

// jobLog downloads the log of one Actions job. Unlike `gh run view --log`,
// this works as soon as the job itself has finished, while the rest of the
// workflow run is still going.
func (c *client) jobLog(ctx context.Context, pr prRef, jobID string) (string, error) {
	u := fmt.Sprintf("%s/repos/%s/%s/actions/jobs/%s/logs", c.rest, pr.Owner, pr.Repo, jobID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", "gh-waitor")
	resp, err := c.http.Do(req) // does not follow redirects
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode/100 != 3 || !strings.HasPrefix(loc, "https://") {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	// The log lives on a storage host behind a signed link: fetch it with a
	// plain client, without the token.
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, loc, nil)
	if err != nil {
		return "", err
	}
	resp, err = (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d from log storage", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	return string(raw), err
}

// logExcerpt cuts a job log down to what explains the failure: the lines
// leading up to the first error annotation, and every later error annotation.
// Without any annotation it is the end of the log.
func logExcerpt(log string, context int) string {
	lines := strings.Split(strings.ReplaceAll(log, "\r\n", "\n"), "\n")
	first := -1
	for i, l := range lines {
		l = ansiRe.ReplaceAllString(logStampRe.ReplaceAllString(l, ""), "")
		l = clean(l, false)
		if len(l) > maxLogLine {
			l = l[:maxLogLine] + "…"
		}
		lines[i] = strings.TrimRight(l, " ")
		if first < 0 && strings.HasPrefix(lines[i], "##[error]") {
			first = i
		}
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var out []string
	add := func(l string) {
		if l == "" && (len(out) == 0 || out[len(out)-1] == "") {
			return // no leading or repeated blank lines
		}
		out = append(out, l)
	}
	if first < 0 {
		for _, l := range lines[max(0, len(lines)-context):] {
			add(l)
		}
		return strings.Join(out, "\n")
	}
	for _, l := range lines[max(0, first-context) : first+1] {
		add(l)
	}
	seen := map[string]bool{lines[first]: true}
	for _, l := range lines[first+1:] {
		if strings.HasPrefix(l, "##[error]") && !seen[l] {
			seen[l] = true
			add(l)
		}
	}
	return strings.Join(out, "\n")
}

// attachLogs fills in the log excerpt of each failed Actions job.
func attachLogs(ctx context.Context, c *client, pr prRef, checks []check, context int) {
	fetched := 0
	for i := range checks {
		m := jobURLRe.FindStringSubmatch(checks[i].URL)
		if m == nil || checks[i].State != stateFail {
			continue
		}
		if fetched++; fetched > maxLogJobs {
			checks[i].LogNote = fmt.Sprintf("log not fetched: only the first %d failed jobs are", maxLogJobs)
			continue
		}
		log, err := c.jobLog(ctx, pr, m[1])
		if err != nil {
			checks[i].LogNote = "log not available: " + err.Error()
			continue
		}
		checks[i].Log = logExcerpt(log, context)
	}
}
