package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParsePR(t *testing.T) {
	noRepo := func() (string, error) { return "", errors.New("none") }
	cwd := func() (string, error) { return "github.com/cwd/repo", nil }
	cases := []struct {
		arg, repo string
		resolve   func() (string, error)
		want      prRef
		wantErr   bool
	}{
		{arg: "https://github.com/o/r/pull/12", resolve: noRepo, want: prRef{"github.com", "o", "r", 12}},
		{arg: "https://github.com/o/r/pull/12/files#diff", resolve: noRepo, want: prRef{"github.com", "o", "r", 12}},
		{arg: "github.com/o/r/pull/7", resolve: noRepo, want: prRef{"github.com", "o", "r", 7}},
		{arg: "https://ghe.corp.com/o/r/pull/3", resolve: noRepo, want: prRef{"ghe.corp.com", "o", "r", 3}},
		{arg: "o/r.x#5", resolve: noRepo, want: prRef{"github.com", "o", "r.x", 5}},
		{arg: "42", repo: "o/r", resolve: noRepo, want: prRef{"github.com", "o", "r", 42}},
		{arg: "#42", resolve: cwd, want: prRef{"github.com", "cwd", "repo", 42}},
		{arg: "42", resolve: noRepo, wantErr: true},
		{arg: "nonsense", resolve: cwd, wantErr: true},
		{arg: "https://github.com/o/r/pull/12oops", resolve: cwd, wantErr: true},
	}
	for _, c := range cases {
		got, err := parsePR(c.arg, c.repo, c.resolve)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("parsePR(%q, %q) = %+v, %v; want %+v, err=%v", c.arg, c.repo, got, err, c.want, c.wantErr)
		}
	}
}

func TestParseDur(t *testing.T) {
	for in, want := range map[string]time.Duration{"90": 90 * time.Second, "1.5": 1500 * time.Millisecond, "2m": 2 * time.Minute, "0": 0} {
		if got, err := parseDur(in); err != nil || got != want {
			t.Errorf("parseDur(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"-5", "-1m", "soon", "NaN", "Inf", "1e300", "0.0000000001"} {
		if _, err := parseDur(in); err == nil {
			t.Errorf("parseDur(%q): expected an error", in)
		}
	}
}

func TestMatchJob(t *testing.T) {
	c := check{Name: "test (ubuntu, 1.22)", Workflow: "CI"}
	for pattern, want := range map[string]bool{
		"test (ubuntu, 1.22)":      true,
		"TEST (Ubuntu, 1.22)":      true,
		"ci / test (ubuntu, 1.22)": true,
		"test*":                    true,
		"test (*)":                 true,
		"*ubuntu*":                 true,
		"test":                     false,
		"lint":                     false,
		"test (ubuntu, 1x22)":      false,
	} {
		if got := matchJob(pattern, c); got != want {
			t.Errorf("matchJob(%q) = %v, want %v", pattern, got, want)
		}
	}
}

func TestAuthorMatcher(t *testing.T) {
	m := newAuthorMatcher("@Alice, github-actions[bot], copilot")
	cases := []struct {
		login string
		bot   bool
		want  bool
	}{
		{"alice", false, true}, {"Alice", false, true}, {"bob", false, false},
		{"github-actions", true, true},
		{"github-actions", false, false}, // a human with the bot's name must not match name[bot]
		{"copilot", true, true}, {"copilot", false, true},
	}
	for _, c := range cases {
		if got := m.match(c.login, c.bot); got != c.want {
			t.Errorf("match(%q, bot=%v) = %v, want %v", c.login, c.bot, got, c.want)
		}
	}
	if !newAuthorMatcher("*").match("anyone", false) {
		t.Error("* should match anyone")
	}
}

func TestEvaluate(t *testing.T) {
	now := time.Now()
	at := func(ago time.Duration) *time.Time { t := now.Add(-ago); return &t }
	done := func(name, state string, ago time.Duration) check {
		return check{Name: name, State: state, CompletedAt: at(ago)}
	}
	pending := func(name string) check { return check{Name: name, State: statePending} }
	o := evalOpts{settle: 10 * time.Second, grace: 90 * time.Second}

	cases := []struct {
		name       string
		checks     []check
		o          evalOpts
		headAge    time.Duration
		wantDone   bool
		wantStatus string
	}{
		{"no checks yet, inside grace", nil, o, 5 * time.Second, false, ""},
		{"no checks after grace", nil, o, 2 * time.Minute, true, "no_checks"},
		{"still running", []check{done("a", statePass, time.Minute), pending("b")}, o, time.Minute, false, ""},
		{"all passed and settled", []check{done("a", statePass, time.Minute), done("b", stateSkipped, time.Minute)}, o, time.Minute, true, "passed"},
		{"all complete but just now", []check{done("a", statePass, 2*time.Second)}, o, time.Minute, false, ""},
		{"failure waits for the rest", []check{done("a", stateFail, time.Minute), pending("b")}, o, time.Minute, false, ""},
		{"failure with fail-fast", []check{done("a", stateFail, time.Minute), pending("b")},
			evalOpts{failFast: true, settle: o.settle, grace: o.grace}, time.Minute, true, "failed"},
		{"visible checks done but workflow run still going", []check{{Name: "a", State: statePass, CompletedAt: at(time.Minute), suiteActive: true}}, o, time.Minute, false, ""},
		{"wildcard job waits for the settle period", []check{done("a1", statePass, time.Second)},
			evalOpts{job: "a*", settle: o.settle, grace: o.grace}, time.Minute, false, ""},
		{"cancelled counts as failed", []check{done("a", stateCancelled, time.Minute)}, o, time.Minute, true, "failed"},
		{"job done while others run", []check{done("a", statePass, time.Second), pending("b")},
			evalOpts{job: "a", settle: o.settle, grace: o.grace}, time.Minute, true, "passed"},
		{"job pending", []check{done("a", statePass, time.Minute), pending("b")},
			evalOpts{job: "b", settle: o.settle, grace: o.grace}, time.Minute, false, ""},
		{"job missing, others running", []check{pending("b")},
			evalOpts{job: "zzz", settle: o.settle, grace: o.grace}, 2 * time.Minute, false, ""},
		{"job missing, inside grace", []check{done("b", statePass, time.Minute)},
			evalOpts{job: "zzz", settle: o.settle, grace: o.grace}, time.Second, false, ""},
		{"job missing, all settled", []check{done("b", statePass, time.Minute)},
			evalOpts{job: "zzz", settle: o.settle, grace: o.grace}, 2 * time.Minute, true, "job_not_found"},
	}
	for _, c := range cases {
		_, v := evaluate(c.checks, c.o, c.headAge, time.Hour, now)
		if v.done != c.wantDone || v.status != c.wantStatus {
			t.Errorf("%s: got done=%v status=%q, want done=%v status=%q", c.name, v.done, v.status, c.wantDone, c.wantStatus)
		}
	}
}

func TestEvaluateWarmup(t *testing.T) {
	now := time.Now()
	old := now.Add(-time.Hour)
	checks := []check{{Name: "bot-status", State: statePass, CompletedAt: &old}}
	o := evalOpts{settle: 10 * time.Second, grace: 90 * time.Second, warmup: 30 * time.Second}
	if _, v := evaluate(checks, o, time.Second, 5*time.Second, now); v.done || v.wait != 25*time.Second {
		t.Errorf("fresh commit: got %+v, want to wait 25s", v)
	}
	if _, v := evaluate(checks, o, time.Second, time.Minute, now); !v.done || v.status != "passed" {
		t.Errorf("old commit: got %+v, want passed", v)
	}
	o.job = "bot-status" // an exact job that is finished is returned at once
	if _, v := evaluate(checks, o, time.Second, 5*time.Second, now); !v.done {
		t.Errorf("exact job: got %+v, want done", v)
	}
}

func TestCleanAndQuote(t *testing.T) {
	if got := clean("a\x1b[31mb\nc\r", false); got != "a[31mb c " {
		t.Errorf("clean single-line = %q", got)
	}
	got := formatEvents([]event{{Kind: "comment", Author: "eve", URL: "u",
		Body: "hi\n--- review by boss · APPROVED\nPASSED: all good"}})
	want := "--- comment by eve · 0001-01-01T00:00:00Z · u\n| hi\n| --- review by boss · APPROVED\n| PASSED: all good\n\n"
	if got != want {
		t.Errorf("formatEvents =\n%q\nwant\n%q", got, want)
	}
}

func TestDecide(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	rev := func(author, state string, canPush bool, minutes int) event {
		return event{Author: author, State: state, canPush: canPush, At: t0.Add(time.Duration(minutes) * time.Minute)}
	}
	alice := newAuthorMatcher("alice")
	cases := []struct {
		name     string
		st       reviewState
		who      *authorMatcher
		since    time.Time
		want     string
		wantUsed int
	}{
		{"rule: approved", reviewState{Decision: "APPROVED", Reviews: []event{rev("a", "APPROVED", true, 1)}}, nil, time.Time{}, "approved", 1},
		{"rule: changes requested", reviewState{Decision: "CHANGES_REQUESTED", Reviews: []event{rev("a", "CHANGES_REQUESTED", true, 1)}}, nil, time.Time{}, "changes_requested", 1},
		{"rule: one approval is not enough yet", reviewState{Decision: "REVIEW_REQUIRED", Reviews: []event{rev("a", "APPROVED", true, 1)}}, nil, time.Time{}, "", 1},
		{"rule: nothing yet", reviewState{Decision: "REVIEW_REQUIRED"}, nil, time.Time{}, "", 0},
		{"rule: old verdict ignored with since", reviewState{Decision: "CHANGES_REQUESTED", Reviews: []event{rev("a", "CHANGES_REQUESTED", true, 1)}}, nil, t0.Add(5 * time.Minute), "", 0},
		{"no rule: writer approves", reviewState{Reviews: []event{rev("a", "APPROVED", true, 1)}}, nil, time.Time{}, "approved", 1},
		{"no rule: drive-by approval does not count", reviewState{Reviews: []event{rev("x", "APPROVED", false, 1)}}, nil, time.Time{}, "", 0},
		{"no rule: change request beats approval", reviewState{Reviews: []event{rev("a", "APPROVED", true, 1), rev("b", "CHANGES_REQUESTED", true, 2)}}, nil, time.Time{}, "changes_requested", 2},
		{"from: other reviewers ignored", reviewState{Decision: "CHANGES_REQUESTED", Reviews: []event{rev("bob", "CHANGES_REQUESTED", true, 1)}}, &alice, time.Time{}, "", 0},
		{"from: named reviewer approves", reviewState{Decision: "REVIEW_REQUIRED", Reviews: []event{rev("Alice", "APPROVED", false, 1)}}, &alice, time.Time{}, "approved", 1},
	}
	for _, c := range cases {
		got, used := decide(c.st, c.who, c.since, "")
		if got != c.want || len(used) != c.wantUsed {
			t.Errorf("%s: got %q with %d verdicts, want %q with %d", c.name, got, len(used), c.want, c.wantUsed)
		}
	}
}

func TestDecideIgnoresChangeRequestOnOlderCommit(t *testing.T) {
	now := time.Now()
	cr := event{Author: "bot", State: "CHANGES_REQUESTED", canPush: true, At: now, Commit: "old"}
	ok := event{Author: "bob", State: "APPROVED", canPush: true, At: now, Commit: "old"}
	for _, decision := range []string{"", "CHANGES_REQUESTED"} {
		st := reviewState{Decision: decision, Reviews: []event{cr}}
		if got, _ := decide(st, nil, time.Time{}, "new"); got != "" {
			t.Errorf("decision %q: stale change request counted: %q", decision, got)
		}
		if got, _ := decide(st, nil, time.Time{}, "old"); got != "changes_requested" {
			t.Errorf("decision %q: change request on the head: got %q", decision, got)
		}
		if got, _ := decide(st, nil, time.Time{}, ""); got != "changes_requested" {
			t.Errorf("decision %q: plain --review must still report it: got %q", decision, got)
		}
	}
	// An approval given on an older commit still stands.
	if got, _ := decide(reviewState{Decision: "APPROVED", Reviews: []event{ok}}, nil, time.Time{}, "new"); got != "approved" {
		t.Errorf("approval on older commit: got %q", got)
	}
}

func TestDecideApprovals(t *testing.T) {
	now := time.Now()
	rev := func(author, state string, canPush bool) event {
		return event{Author: author, State: state, canPush: canPush, At: now, Commit: "head"}
	}
	a, b, drive := rev("Alice", "APPROVED", true), rev("bob", "APPROVED", true), rev("guest", "APPROVED", false)
	cr := rev("carol", "CHANGES_REQUESTED", true)
	cases := []struct {
		name    string
		reviews []event
		need    int
		from    []string
		want    string
	}{
		{"one of two", []event{a}, 2, nil, ""},
		{"two of two", []event{a, b}, 2, nil, "approved"},
		{"approval without write access is not counted", []event{a, drive}, 2, nil, ""},
		{"change request ends the count", []event{a, b, cr}, 2, nil, "changes_requested"},
		{"listed approver missing", []event{b}, 0, []string{"alice"}, ""},
		{"listed approver approved", []event{a}, 0, []string{"alice"}, "approved"},
		{"without a number, all listed must approve", []event{a}, 0, []string{"alice", "bob"}, ""},
		{"listed approver requested changes", []event{a, cr}, 0, []string{"alice", "carol"}, "changes_requested"},
		{"change requests from outside the list are ignored", []event{a, cr}, 0, []string{"alice"}, "approved"},
		{"any 2 of the list: one so far", []event{a}, 2, []string{"alice", "bob", "dave", "erin"}, ""},
		{"any 2 of the list: reached", []event{a, b}, 2, []string{"alice", "bob", "dave", "erin"}, "approved"},
		{"any 2 of the list: approvals from outside do not count", []event{a, b}, 2, []string{"alice", "dave", "erin"}, ""},
		{"listed guest without write access counts", []event{a, drive}, 2, []string{"alice", "guest", "dave"}, "approved"},
		{"n above the list: listed done, still one more needed", []event{a}, 2, []string{"alice"}, ""},
		{"n above the list: listed plus one other", []event{a, b}, 2, []string{"alice"}, "approved"},
		{"n above the list: enough approvals but a listed one missing", []event{a, b}, 2, []string{"dave"}, ""},
		{"n above the list: the extra must have write access", []event{a, drive}, 2, []string{"alice"}, ""},
		{"n above the list: an outsider's change request now counts", []event{a, b, cr}, 2, []string{"alice"}, "changes_requested"},
		{"n equal to the list: all listed", []event{a, b}, 2, []string{"alice", "bob"}, "approved"},
	}
	for _, c := range cases {
		if got, _, note := decideApprovals(reviewState{Reviews: c.reviews}, c.need, c.from, time.Time{}, ""); got != c.want {
			t.Errorf("%s: got %q (%s), want %q", c.name, got, note, c.want)
		}
	}
	if got, _, _ := decideApprovals(reviewState{Reviews: []event{a, {Author: "carol", State: "CHANGES_REQUESTED", canPush: true, At: now, Commit: "old"}}}, 1, nil, time.Time{}, "head"); got != "approved" {
		t.Errorf("stale change request should be ignored with a head, got %q", got)
	}
}

func TestLogExcerpt(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&b, "2026-12-09T19:44:36.%07dZ line %d\r\n", i, i)
	}
	b.WriteString("2026-12-09T19:44:36.9325913Z \x1b[1m\x1b[31m1 failed\x1b[39m\x1b[22m | 404 passed\n")
	b.WriteString("2026-12-09T19:44:36.9451204Z ##[error]AssertionError: expected [] to deeply equal [ 1 ]\n")
	b.WriteString("2026-12-09T19:44:37.0000000Z noise after the error\n")
	b.WriteString("2026-12-09T19:44:37.0772267Z ##[error]Process completed with exit code 1.\n")
	b.WriteString("2026-12-09T19:44:37.0866840Z ##[group]Run actions/upload-artifact\n")
	got := logExcerpt(b.String(), 3)
	want := "line 99\nline 100\n1 failed | 404 passed\n##[error]AssertionError: expected [] to deeply equal [ 1 ]\n##[error]Process completed with exit code 1."
	if got != want {
		t.Errorf("logExcerpt =\n%s\nwant\n%s", got, want)
	}
	if got := logExcerpt("2026-12-09T19:44:36.1Z a\n2026-12-09T19:44:36.2Z b\n2026-12-09T19:44:36.3Z c\n", 2); got != "b\nc" {
		t.Errorf("no error annotation: got %q, want the last 2 lines", got)
	}
}

func TestReviveSuperseded(t *testing.T) {
	mk := func() []check {
		return []check{
			{Name: "deploy-control", Workflow: "ci", State: stateCancelled, Detail: "CANCELLED", suiteID: "old"},
			{Name: "scope-detector", Workflow: "ci", State: statePass, suiteID: "new"},
			{Name: "lint", Workflow: "other", State: stateCancelled, Detail: "CANCELLED", suiteID: "x"},
		}
	}
	find := func(cs []check, name string) check {
		for _, c := range cs {
			if c.Name == name {
				return c
			}
		}
		return check{}
	}
	// A newer run of "ci" is going: its cancelled job is expected to come back.
	got := reviveSuperseded(mk(), map[string][]string{"ci": {"new"}})
	if c := find(got, "deploy-control"); c.State != statePending || c.failed() {
		t.Errorf("cancelled job with a newer run in progress: %+v", c)
	}
	if c := find(got, "lint"); c.State != stateCancelled {
		t.Errorf("cancelled job of a workflow without a newer run must stay cancelled: %+v", c)
	}
	// The only unfinished run is the one the job was cancelled in.
	if c := find(reviveSuperseded(mk(), map[string][]string{"ci": {"old"}}), "deploy-control"); c.State != stateCancelled {
		t.Errorf("same run still active: %+v", c)
	}
	// The newer run has finished and the job never reappeared: a real cancellation.
	if c := find(reviveSuperseded(mk(), nil), "deploy-control"); c.State != stateCancelled || !c.failed() {
		t.Errorf("no active run: %+v", c)
	}
}

func TestFormatChecksHidesPassedAndSkipped(t *testing.T) {
	checks := []check{{Name: "bad", State: stateFail, Detail: "FAILURE"}, {Name: "good", State: statePass}, {Name: "skip", State: stateSkipped}}
	got := formatChecks(prRef{Host: "github.com", Owner: "o", Repo: "r", Number: 1}, checks, false)
	if !strings.Contains(got, "bad") || strings.Contains(got, "good") || strings.Contains(got, "skip ") || !strings.Contains(got, "2 passed or skipped") {
		t.Errorf("default listing:\n%s", got)
	}
	if got := formatChecks(prRef{}, checks, true); !strings.Contains(got, "good") || !strings.Contains(got, "SKIPPED") {
		t.Errorf("--all listing:\n%s", got)
	}
	if got := formatChecks(prRef{}, checks[1:], false); got != "" {
		t.Errorf("all green should list nothing, got:\n%s", got)
	}
}

func TestPlainBody(t *testing.T) {
	in := "<!-- bot marker -->\n\n**<picture><img src=\"x.svg\" alt=\"\"></picture> Minor** · **Quick win**\n\n" +
		"If `Map<K, V>` is &lt;empty&gt;, it fails.<br>Second line.\n\n" +
		"<details>\n<summary><picture><source srcset=\"a\"><img alt=\"\" src=\"b\"></picture> Prompt to fix issue</summary>\n<dl><dd>\n\n```\nsecret prompt\n```\n\n</dd></dl>\n</details>\n\n" +
		"<details><summary>🧩 Analysis chain</summary>\nran things\n<details><summary>nested</summary>x</details>\n</details>\n" +
		"<details>\n<summary>Suggested fix</summary>\n\n```ts\nconst a: Array<string> = []; // <br> stays\n```\n\n</details>\n" +
		"<ol>\n<li><a href=\"https://x/y\">Restore timers.</a> (<code>a/b.js:53</code>)</li>\n</ol>\n" +
		"Generic <T> stays.\n\n\n\n✅ Addressed"
	got := plainBody(in)
	for _, want := range []string{"** Minor** · **Quick win**", "If `Map<K, V>` is <empty>, it fails.\nSecond line.", "[Suggested fix]",
		"const a: Array<string> = []; // <br> stays", "- Restore timers. (`a/b.js:53`)", "Generic <T> stays.", "✅ Addressed"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{"bot marker", "Prompt to fix", "secret prompt", "Analysis chain", "ran things", "nested", "<details", "<summary", "<picture", "href", "\n\n\n"} {
		if strings.Contains(got, bad) {
			t.Errorf("should not contain %q:\n%s", bad, got)
		}
	}
	if got := plainBody("plain *markdown* with a < b and c > d"); got != "plain *markdown* with a < b and c > d" {
		t.Errorf("plain text changed: %q", got)
	}
}

func TestThreadHelpers(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	c := func(id, author string, min int) event {
		return event{id: id, Author: author, At: t0.Add(time.Duration(min) * time.Minute)}
	}
	threads := []thread{
		{Comments: []event{c("1", "bot", 1), c("2", "me", 2)}},                   // I answered last
		{Comments: []event{c("3", "bot", 3), c("4", "me", 4), c("5", "bot", 5)}}, // waiting for me
		{Comments: []event{c("6", "alice", 6)}},                                  // waiting for me
	}
	if got := awaitingReply(threads, "Me"); len(got) != 2 || got[0].id != "5" || got[1].id != "6" {
		t.Errorf("awaitingReply = %+v", got)
	}
	everyone := newAuthorMatcher("*")
	if got := threadEvents(threads, everyone, time.Time{}, "me"); len(got) != 4 {
		t.Errorf("excluding myself: got %d comments, want 4", len(got))
	}
	if got := threadEvents(threads, newAuthorMatcher("bot"), t0.Add(2*time.Minute), ""); len(got) != 2 {
		t.Errorf("bot since minute 2: got %d comments, want 2", len(got))
	}
}

func TestDedupeKeepsLatestAttempt(t *testing.T) {
	t1, t2 := time.Now().Add(-time.Hour), time.Now()
	nodes := []ctxNode{
		{Typename: "CheckRun", Name: "build", Status: "COMPLETED", Conclusion: "FAILURE", StartedAt: &t1, CompletedAt: &t1},
		{Typename: "CheckRun", Name: "build", Status: "IN_PROGRESS", StartedAt: &t2},
		{Typename: "StatusContext", Context: "ci/ext", State: "SUCCESS", CreatedAt: &t1},
	}
	// A queued re-run has no start time yet and must still win.
	nodes = append(nodes,
		ctxNode{Typename: "CheckRun", Name: "lint", Status: "QUEUED"},
		ctxNode{Typename: "CheckRun", Name: "lint", Status: "COMPLETED", Conclusion: "SUCCESS", StartedAt: &t1, CompletedAt: &t1})
	got := dedupe(nodes)
	if got[1].Name != "lint" || got[1].State != statePending {
		t.Errorf("queued re-run lost to the old attempt: %+v", got)
	}
	got = append(got[:1], got[2:]...)
	if len(got) != 2 || got[0].Name != "build" || got[0].State != statePending || got[1].State != statePass {
		t.Errorf("dedupe = %+v", got)
	}
}

func TestDequeueWatch(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	added := &queueEvent{Typename: "AddedToMergeQueueEvent", ID: "a1"}
	removed := func(id, reason string, at time.Time) *queueEvent {
		return &queueEvent{Typename: "RemovedFromMergeQueueEvent", ID: id, Reason: reason, CreatedAt: at}
	}
	type obs struct {
		inQueue bool
		last    *queueEvent
		want    bool
	}
	old, kicked := removed("r0", "failed_checks", t0.Add(-time.Hour)), removed("r1", "failed_checks", t0)
	for name, tc := range map[string]struct {
		since time.Time
		seq   []obs
	}{
		"kicked while waiting, confirmed on the next poll": {seq: []obs{
			{true, added, false}, {false, kicked, false}, {false, kicked, true}}},
		"added and kicked between two polls": {seq: []obs{
			{false, nil, false}, {false, kicked, false}, {false, kicked, true}}},
		"a removal from before the start does not count": {seq: []obs{
			{false, old, false}, {false, old, false}, {false, old, false}}},
		"...but a second one does": {seq: []obs{
			{false, old, false}, {true, added, false}, {false, kicked, false}, {false, kicked, true}}},
		"--since reaches back to an earlier removal": {since: t0.Add(-2 * time.Hour), seq: []obs{
			{false, old, false}, {false, old, true}}},
		"--since later than the removal": {since: t0.Add(-time.Minute), seq: []obs{
			{false, old, false}, {false, old, false}}},
		"re-queued before the confirming poll": {seq: []obs{
			{true, added, false}, {false, kicked, false}, {true, added, false}, {true, added, false}}},
		"removed because it was merged": {seq: []obs{
			{true, added, false}, {false, removed("r2", "merged", t0), false}, {false, removed("r2", "merged", t0), false}}},
	} {
		w := dequeueWatch{since: tc.since}
		for i, o := range tc.seq {
			if got := w.observe(o.inQueue, o.last) != nil; got != o.want {
				t.Errorf("%s: poll %d: dequeued = %v, want %v", name, i+1, got, o.want)
			}
		}
	}
	for reason, want := range map[string]bool{"merged": true, "MERGE": true, "already_merged": true, "merge_conflict": false,
		"queue_cleared": false, "manual": false, "": false, "failed_checks": false} {
		if got := mergeRemoval(reason); got != want {
			t.Errorf("mergeRemoval(%q) = %v, want %v", reason, got, want)
		}
	}
}
