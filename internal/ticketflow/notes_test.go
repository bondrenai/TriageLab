package ticketflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bondrenai/TriageLab/internal/casefile"
)

func completedTicketReport(t *testing.T, flow *Flow, f *fixture) (string, map[string]any) {
	t.Helper()
	ctx := t.Context()
	f.reply()
	preview, err := flow.Preview(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	tracked, err := flow.Track(ctx, 42, preview.Revision)
	if err != nil {
		t.Fatal(err)
	}
	var source map[string]any
	launched, err := flow.Approve(ctx, 42, tracked.Plan, func(c casefile.Case, _ RunTarget, reserve func() error) error {
		source = c.Source
		return reserve()
	})
	if err != nil {
		t.Fatal(err)
	}
	return launched.RunID, map[string]any{
		"run_id": launched.RunID, "status": "completed", "outcome": "reproduced", "finished_at": "2026-11-08T12:10:00Z",
		"case":     map[string]any{"source": source},
		"analysis": map[string]any{"summary": "The 5 ms timeout was reproduced. Raising it to 5 seconds passed. {{ticket.description}}"},
		"experiments": []any{
			map[string]any{"process_id": "proc-a", "command": []any{"python3", "app.py"}, "exit_code": json.Number("1"), "stderr": "private output"},
			map[string]any{"process_id": "proc-b", "command": []any{"python3", "app.py", "--timeout-ms=5000"}, "exit_code": json.Number("0")},
		},
	}
}

func noteTestFlow(t *testing.T, dir string, f *fixture) *Flow {
	t.Helper()
	flow := openTestFlow(t, dir, f, false)
	flow.settings.InternalNotes = true
	flow.oauth = flow.source.(*zendesk).oauth
	return flow
}

func TestInternalNotePreviewAndDurableDelivery(t *testing.T) {
	for _, tc := range []struct {
		name           string
		providerStatus int
		status         string
		commentID      int64
	}{
		{"posted", 0, "posted", 123},
		{"unconfirmed", http.StatusServiceUnavailable, "unconfirmed", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.mu.Lock()
			f.noteStatus = tc.providerStatus
			f.mu.Unlock()
			dir := filepath.Join(t.TempDir(), "cases")
			flow := noteTestFlow(t, dir, f)
			id, saved := completedTicketReport(t, flow, f)
			preview := flow.NotePreview(id, saved)
			if preview == nil || !preview.CanPost || preview.TicketID != 42 || preview.Plan == "" || f.count() != 0 {
				t.Fatalf("expected a read-only note preview: %+v", preview)
			}
			if !strings.Contains(preview.Body, "Raising it to 5 seconds passed.") || !strings.Contains(preview.Body, "proc-b") ||
				strings.Contains(preview.Body, "private output") || strings.Contains(preview.Body, "{{") {
				t.Fatalf("unexpected note content: %q", preview.Body)
			}
			if _, err := flow.PostNote(t.Context(), id, saved, "stale", ""); !errors.Is(err, ErrChanged) || f.count() != 0 {
				t.Fatalf("stale preview posted a note: %v", err)
			}
			note, err := flow.PostNote(t.Context(), id, saved, preview.Plan, "")
			if err != nil || note.Status != tc.status || note.CommentID != tc.commentID || f.count() != 1 || f.noteBody != preview.Body {
				t.Fatalf("note delivery differed from preview: %+v %v", note, err)
			}
			if err := flow.Close(); err != nil {
				t.Fatal(err)
			}
			flow = noteTestFlow(t, dir, f)
			restored := flow.NotePreview(id, saved)
			if restored == nil || restored.Status != tc.status || restored.CommentID != tc.commentID || restored.CanPost {
				t.Fatalf("delivery outcome did not survive restart: %+v", restored)
			}
			_, _ = flow.PostNote(context.Background(), id, saved, preview.Plan, "")
			if f.count() != 1 {
				t.Fatal("repeated approval posted another note")
			}
		})
	}
}

func TestInternalNoteHeldWhenSummaryMayDisclose(t *testing.T) {
	f := newFixture(t)
	flow := noteTestFlow(t, filepath.Join(t.TempDir(), "cases"), f)
	id, saved := completedTicketReport(t, flow, f)
	if err := flow.store.save(Case{TicketID: 43, Account: f.server.URL, State: "review",
		Requester: &Requester{Name: "Rival Customer", Email: "rival@example.test"}}); err != nil {
		t.Fatal(err)
	}
	saved["analysis"].(map[string]any)["summary"] = "The 5 ms timeout was reproduced. Rival Customer reported the same."
	preview := flow.NotePreview(id, saved)
	if preview == nil || preview.Status != "blocked" || preview.Plan == "" || !preview.CanPost ||
		len(preview.Findings) != 1 || !strings.Contains(preview.Findings[0], "another tracked requester's identity") {
		t.Fatalf("disclosing note was not held with an editable plan: %+v", preview)
	}
	if _, err := flow.PostNote(t.Context(), id, saved, "", ""); !errors.Is(err, ErrChanged) || f.count() != 0 {
		t.Fatalf("held note was posted without a plan: %v %d", err, f.count())
	}
	if _, err := flow.PostNote(t.Context(), id, saved, preview.Plan, ""); !errors.Is(err, ErrBlocked) || f.count() != 0 {
		t.Fatalf("held note was posted unedited: %v %d", err, f.count())
	}
	stillDisclosing := strings.Replace(preview.Body, "Rival Customer reported the same.", "Rival  Customer reported the same.", 1)
	held, err := flow.PostNote(t.Context(), id, saved, preview.Plan, stillDisclosing)
	if err != nil || held.Status != "blocked" || held.Plan != preview.Plan || len(held.Findings) != 1 ||
		held.Body != stillDisclosing || f.count() != 0 {
		t.Fatalf("disclosing edit was posted or rewritten: %+v %v %d", held, err, f.count())
	}
	corrected := strings.Replace(preview.Body, "Rival Customer reported the same.", "another customer reported the same.", 1)
	note, err := flow.PostNote(t.Context(), id, saved, preview.Plan, corrected)
	if err != nil || note.Status != "posted" || note.CommentID == 0 || f.count() != 1 || f.noteBody != corrected {
		t.Fatalf("corrected edit was not delivered exactly as reviewed: %+v %v %d", note, err, f.count())
	}
	if delivered := flow.Cases()[0].Note; delivered == nil || delivered.Body != corrected {
		t.Fatalf("delivery record lost the posted body: %+v", delivered)
	}
}

func TestInvestigationNoteEditBeforePosting(t *testing.T) {
	f := newFixture(t)
	flow := noteTestFlow(t, filepath.Join(t.TempDir(), "cases"), f)
	id, saved := completedTicketReport(t, flow, f)
	preview := flow.NotePreview(id, saved)
	if preview == nil || preview.Status != "ready" || preview.Automatic {
		t.Fatalf("expected a ready human-reviewed note: %+v", preview)
	}
	edited := strings.Replace(preview.Body, "The 5 ms timeout was reproduced.", "The reported timeout was reproduced after review.", 1)
	if edited == preview.Body {
		t.Fatal("test edit did not change the generated note")
	}
	if _, err := flow.PostNote(t.Context(), id, saved, preview.Plan, "   "); !errors.Is(err, ErrBlocked) || f.count() != 0 {
		t.Fatalf("blank edit was posted: %v %d", err, f.count())
	}
	if _, err := flow.PostNote(t.Context(), id, saved, preview.Plan, strings.Repeat("a", MaxNoteBodyBytes+1)); !errors.Is(err, ErrBlocked) || f.count() != 0 {
		t.Fatalf("oversized edit was posted: %v %d", err, f.count())
	}
	note, err := flow.PostNote(t.Context(), id, saved, preview.Plan, edited)
	if err != nil || note.Status != "posted" || f.count() != 1 || f.noteBody != edited || note.Body != edited {
		t.Fatalf("edited note was not delivered exactly as reviewed: %+v %v %d", note, err, f.count())
	}
}

func TestAutomaticInvestigationNotePolicy(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "cases")
	flow := noteTestFlow(t, dir, f)
	id, saved := completedTicketReport(t, flow, f)
	// Without the procedure policy flag the completed run keeps a human in
	// the loop and nothing is posted automatically.
	if result, err := flow.PostAutomaticNote(t.Context(), id, saved); err != nil || result != "skipped" {
		t.Fatalf("automatic note result %q, %v; want skipped", result, err)
	}
	if f.count() != 0 {
		t.Fatalf("note was posted without the automatic policy: %d", f.count())
	}
	if preview := flow.NotePreview(id, saved); preview == nil || preview.Status != "ready" || preview.Automatic {
		t.Fatalf("manual review preview was not preserved: %+v", preview)
	}
	c, ok := flow.store.get(42)
	if !ok {
		t.Fatal("tracked case disappeared")
	}
	c.AutoComment = true
	if err := flow.store.save(c); err != nil {
		t.Fatal(err)
	}
	if preview := flow.NotePreview(id, saved); preview == nil || !preview.Automatic {
		t.Fatalf("policy decision was not reflected in the preview: %+v", preview)
	}
	if result, err := flow.PostAutomaticNote(t.Context(), id, saved); err != nil || result != "posted" {
		t.Fatalf("automatic note result %q, %v; want posted", result, err)
	}
	if f.count() != 1 {
		t.Fatalf("policy-approved note was not posted automatically: %d", f.count())
	}
	if note := flow.Cases()[0].Note; note == nil || note.Status != "posted" || note.CommentID == 0 || note.Body == "" {
		t.Fatalf("automatic delivery was not recorded: %+v", note)
	}
	// Repeated completions, for example a later close operation, never post
	// a second note for the same investigation.
	if result, err := flow.PostAutomaticNote(t.Context(), id, saved); err != nil || result != "skipped" {
		t.Fatalf("automatic note result %q, %v; want skipped", result, err)
	}
	if f.count() != 1 {
		t.Fatalf("automatic policy posted a second note: %d", f.count())
	}
}

func TestInternalNoteRequiresCompletedLinkedReport(t *testing.T) {
	f := newFixture(t)
	flow := noteTestFlow(t, filepath.Join(t.TempDir(), "cases"), f)
	id, saved := completedTicketReport(t, flow, f)
	saved["finished_at"] = nil
	if flow.NotePreview(id, saved) != nil {
		t.Fatal("incomplete report was eligible for a note")
	}
	saved["finished_at"] = "2026-11-08T12:10:00Z"
	saved["case"].(map[string]any)["source"].(map[string]any)["url"] = "https://other.zendesk.com/agent/tickets/42"
	if flow.NotePreview(id, saved) != nil {
		t.Fatal("note preview used a report from another account")
	}
}

// commentTransport fails either the reads or the comment write of a provider
// fixture and counts the writes that reached it.
type commentTransport struct {
	next      http.RoundTripper
	failRead  bool
	failWrite func(*http.Request) (*http.Response, error)
	writes    int
}

func (f *commentTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	write := r.Method == http.MethodPost && !strings.HasSuffix(r.URL.Path, "/query")
	if write && r.URL.Path == "/graphql" {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		write = bytes.Contains(body, []byte("mutation "))
	}
	if write {
		f.writes++
		return f.failWrite(r)
	}
	if f.failRead {
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: http.NoBody}, nil
	}
	return f.next.RoundTrip(r)
}

func TestCommentFailuresSeparateUnsentFromUncertain(t *testing.T) {
	providers := map[string]func(*testing.T) (source, *http.Client, ticket){
		"github": func(t *testing.T) (source, *http.Client, ticket) {
			f := newGitHubFixture(t)
			f.source.writable = true
			current, err := f.source.ticket(t.Context(), 42)
			if err != nil {
				t.Fatal(err)
			}
			return f.source, f.source.client, current
		},
		"gitlab": func(t *testing.T) (source, *http.Client, ticket) {
			f := newGitLabFixture(t)
			f.source.writable = true
			current, err := f.source.ticket(t.Context(), gitlabTestIID)
			if err != nil {
				t.Fatal(err)
			}
			return f.source, f.source.client, current
		},
		"linear": func(t *testing.T) (source, *http.Client, ticket) {
			f := newLinearFixture(t)
			f.source.writable = true
			return f.source, f.source.client, mustLinearTicket(t, f)
		},
		"bondren": func(t *testing.T) (source, *http.Client, ticket) {
			f := newBondrenFixture(t)
			f.source.writable = true
			return f.source, f.source.client, mustBondrenTicket(t, f)
		},
		"jira": func(t *testing.T) (source, *http.Client, ticket) {
			f := newJiraFixture(t)
			f.source.writable = true
			return f.source, f.source.client, mustJiraTicket(t, f)
		},
	}
	for name, open := range providers {
		t.Run(name, func(t *testing.T) {
			s, client, current := open(t)
			transport := &commentTransport{next: client.Transport}
			client.Transport = transport
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			changed := current
			changed.Updated = "earlier"
			closed := current
			closed.Status = "closed"
			for _, tc := range []struct {
				name     string
				ctx      context.Context
				ticket   ticket
				message  string
				failRead bool
				target   error
			}{
				{"failed freshness read", t.Context(), current, "Reviewed", true, nil},
				{"changed ticket", t.Context(), changed, "Reviewed", false, ErrChanged},
				{"closed ticket", t.Context(), closed, "Reviewed", false, ErrBlocked},
				{"invalid body", t.Context(), current, " ", false, nil},
				{"canceled request", canceled, current, "Reviewed", false, context.Canceled},
			} {
				transport.failRead = tc.failRead
				_, err := s.postComment(tc.ctx, tc.ticket, tc.message, true)
				if !notSent(err) || (tc.target != nil && !errors.Is(err, tc.target)) || transport.writes != 0 {
					t.Errorf("%s: %v, writes=%d", tc.name, err, transport.writes)
				}
			}
			transport.failRead = false
			for _, fail := range []func(*http.Request) (*http.Response, error){
				func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") },
				func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: http.NoBody}, nil
				},
				func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusCreated, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
				},
			} {
				transport.writes, transport.failWrite = 0, fail
				if _, err := s.postComment(t.Context(), current, "Reviewed", true); err == nil || notSent(err) || transport.writes != 1 {
					t.Errorf("attempted write was not uncertain: %v, writes=%d", err, transport.writes)
				}
			}
		})
	}
}

func TestZendeskCommentFailuresSeparateUnsentFromUncertain(t *testing.T) {
	f := newFixture(t)
	z := f.connector()
	current, err := z.ticket(t.Context(), 42)
	if err != nil {
		t.Fatal(err)
	}
	pair := z.oauth.pair
	z.oauth.pair = nil
	if _, err := z.postComment(t.Context(), current, "Reviewed", false); !notSent(err) || !errors.Is(err, ErrOAuthRequired) || f.count() != 0 {
		t.Fatalf("missing authorization: %v, writes=%d", err, f.count())
	}
	z.oauth.pair, z.oauth.scope = pair, zendeskReadScopes
	if _, err := z.postComment(t.Context(), current, "Reviewed", false); !notSent(err) || !errors.Is(err, ErrOAuthRequired) || f.count() != 0 {
		t.Fatalf("missing write scope: %v, writes=%d", err, f.count())
	}
	z.oauth.scope = zendeskWriteScopes
	f.mu.Lock()
	f.noteStatus = http.StatusServiceUnavailable
	f.mu.Unlock()
	if _, err := z.postComment(t.Context(), current, "Reviewed", false); err == nil || notSent(err) || f.count() != 1 {
		t.Fatalf("attempted write was not uncertain: %v, writes=%d", err, f.count())
	}
}

func TestZendeskClarificationReceiptMustNotBePrivate(t *testing.T) {
	for _, tc := range []struct {
		name, audit string
		ok          bool
	}{
		{"public comment", `{"ticket_id":42,"events":[{"id":7,"type":"Change"},{"id":123,"type":"Comment","public":true}]}`, true},
		{"no audit", `null`, true},
		{"stored as private", `{"ticket_id":42,"events":[{"id":123,"type":"Comment","public":false}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			z := f.connector()
			z.client.Transport = attachmentTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader(`{"ticket":{"id":42},"audit":` + tc.audit + `}`))}, nil
			})
			_, err := z.postComment(t.Context(), ticket{ID: 42, Updated: "2026-11-08T12:00:00Z"}, "Which version?", true)
			if (err == nil) != tc.ok || notSent(err) {
				t.Fatalf("clarification receipt: %v", err)
			}
		})
	}
}
