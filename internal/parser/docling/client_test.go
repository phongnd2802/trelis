package docling

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// submission is one multipart request the fake docling-serve received.
type submission struct {
	fields   map[string][]string
	filename string
	content  []byte
}

// fakeDocling is a hand-controlled docling-serve for the client tests: it
// records every submission and answers the async endpoints in order.
type fakeDocling struct {
	mu          sync.Mutex
	submissions []submission
	polls       int
	// pollStatuses are returned in order; the last one repeats.
	pollStatuses []string
	// result is served by GET /v1/result/{task_id}.
	result map[string]any
	// statusCode, when non-zero, answers every endpoint with it.
	statusCode int
	// body is what an error status answers.
	body string
	// submitCode answers only the submit endpoint with it.
	submitCode int
	srv        *httptest.Server
}

func newFakeDocling(t *testing.T) *fakeDocling {
	t.Helper()
	f := &fakeDocling{
		pollStatuses: []string{"success"},
		result: map[string]any{
			"document": map[string]any{
				"md_content":   "# Hello\n\nWorld.",
				"json_content": map[string]any{"body": map[string]any{"children": []any{}}},
			},
			"status": "success",
			"errors": []any{},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/convert/file/async", f.submit)
	mux.HandleFunc("GET /v1/status/poll/{task}", f.status)
	mux.HandleFunc("GET /v1/result/{task}", f.convertResult)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDocling) submit(w http.ResponseWriter, r *http.Request) {
	if f.statusCode != 0 || f.submitCode != 0 {
		code := f.statusCode
		if code == 0 {
			code = f.submitCode
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, f.body)
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	file, header, err := r.FormFile("files")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer func() { _ = file.Close() }()
	content, _ := io.ReadAll(file)
	f.mu.Lock()
	f.submissions = append(f.submissions, submission{
		fields:   r.MultipartForm.Value,
		filename: header.Filename,
		content:  content,
	})
	f.mu.Unlock()
	writeJSON(w, map[string]any{"task_id": "task-1", "task_status": "pending"})
}

func (f *fakeDocling) status(w http.ResponseWriter, _ *http.Request) {
	if f.statusCode != 0 {
		w.WriteHeader(f.statusCode)
		_, _ = io.WriteString(w, f.body)
		return
	}
	f.mu.Lock()
	index := f.polls
	f.polls++
	status := f.pollStatuses[min(index, len(f.pollStatuses)-1)]
	f.mu.Unlock()
	if status == "failure" {
		writeJSON(w, map[string]any{"task_id": "task-1", "task_status": "failure"})
		return
	}
	writeJSON(w, map[string]any{"task_id": "task-1", "task_status": status})
}

func (f *fakeDocling) convertResult(w http.ResponseWriter, _ *http.Request) {
	if f.statusCode != 0 {
		w.WriteHeader(f.statusCode)
		_, _ = io.WriteString(w, f.body)
		return
	}
	writeJSON(w, f.result)
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

// newTestClient builds a client on f with a short poll interval.
func newTestClient(t *testing.T, f *fakeDocling) *Client {
	t.Helper()
	client, err := NewClient(Config{
		BaseURL:      f.srv.URL,
		OCREngine:    "easyocr",
		OCRLang:      []string{"en", "vi"},
		PollInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client
}

func TestConvertRunsTheAsyncFlowAndHeartbeatsEveryPoll(t *testing.T) {
	fake := newFakeDocling(t)
	fake.pollStatuses = []string{"started", "pending", "success"}
	heartbeats := 0

	result, err := newTestClient(t, fake).Convert(context.Background(), ConvertRequest{
		FileName: "source.pdf",
		Content:  []byte("%PDF-1.7 bytes"),
		ForceOCR: false,
	}, func() { heartbeats++ })
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if result.Markdown != "# Hello\n\nWorld." {
		t.Errorf("Markdown = %q, want the result's md_content", result.Markdown)
	}
	if !strings.Contains(string(result.Document), `"children"`) {
		t.Errorf("Document = %s, want the result's json_content", result.Document)
	}
	if fake.polls != 3 {
		t.Errorf("polls = %d, want three before success", fake.polls)
	}
	if heartbeats != fake.polls {
		t.Errorf("heartbeats = %d, want one per poll (%d)", heartbeats, fake.polls)
	}
	if len(fake.submissions) != 1 {
		t.Fatalf("submissions = %d, want one", len(fake.submissions))
	}
	got := fake.submissions[0]
	if got.filename != "source.pdf" || !bytes.Equal(got.content, []byte("%PDF-1.7 bytes")) {
		t.Errorf("submitted file = %q with %q, want the request's bytes", got.filename, got.content)
	}
	if want := []string{"md", "json"}; !sameSet(got.fields["to_formats"], want) {
		t.Errorf("to_formats = %v, want %v", got.fields["to_formats"], want)
	}
	if values := got.fields["do_ocr"]; len(values) != 1 || values[0] != "true" {
		t.Errorf("do_ocr = %v, want true", values)
	}
	if values := got.fields["ocr_preset"]; len(values) != 1 || values[0] != "easyocr" {
		t.Errorf("ocr_preset = %v, want the configured easyocr", values)
	}
	if values, ok := got.fields["ocr_engine"]; ok {
		t.Errorf("ocr_engine = %v, want only the non-deprecated ocr_preset", values)
	}
	if want := []string{"en", "vi"}; !sameSet(got.fields["ocr_lang"], want) {
		t.Errorf("ocr_lang = %v, want %v", got.fields["ocr_lang"], want)
	}
}

func sameSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := make(map[string]int, len(got))
	for _, value := range got {
		seen[value]++
	}
	for _, value := range want {
		seen[value]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}

func TestConvertSetsForceOCROnlyForAScannedFile(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(map[bool]string{false: "not scanned", true: "scanned"}[force], func(t *testing.T) {
			fake := newFakeDocling(t)
			if _, err := newTestClient(t, fake).Convert(context.Background(), ConvertRequest{
				FileName: "source.pdf", Content: []byte("%PDF"), ForceOCR: force,
			}, func() {}); err != nil {
				t.Fatalf("Convert: %v", err)
			}
			values, ok := fake.submissions[0].fields["force_ocr"]
			if force {
				if !ok || len(values) != 1 || values[0] != "true" {
					t.Errorf("force_ocr = %v, want true for a scan", values)
				}
				return
			}
			if ok {
				t.Errorf("force_ocr = %v, want it absent when anydoc already tried", values)
			}
		})
	}
}

func TestConvertClassifiesRetryableAndPermanentFailures(t *testing.T) {
	const secret = "provider-body-must-not-leak"
	cases := []struct {
		name    string
		fake    func(*fakeDocling)
		want    error
		message string
	}{
		{
			name:    "submit 500",
			fake:    func(f *fakeDocling) { f.submitCode = http.StatusInternalServerError; f.body = secret },
			want:    ErrUnavailable,
			message: "500",
		},
		{
			name:    "submit 429",
			fake:    func(f *fakeDocling) { f.submitCode = http.StatusTooManyRequests; f.body = secret },
			want:    ErrUnavailable,
			message: "429",
		},
		{
			name:    "submit 400",
			fake:    func(f *fakeDocling) { f.submitCode = http.StatusBadRequest; f.body = secret },
			want:    ErrRejected,
			message: "400",
		},
		{
			name:    "poll 503",
			fake:    func(f *fakeDocling) { f.statusCode = http.StatusServiceUnavailable; f.body = secret },
			want:    ErrUnavailable,
			message: "503",
		},
		{
			name:    "poll 404",
			fake:    func(f *fakeDocling) { f.statusCode = http.StatusNotFound; f.body = secret },
			want:    ErrRejected,
			message: "404",
		},
		{
			name:    "task status failure",
			fake:    func(f *fakeDocling) { f.pollStatuses = []string{"failure"} },
			want:    ErrRejected,
			message: "task-1",
		},
		{
			name:    "task status skipped",
			fake:    func(f *fakeDocling) { f.pollStatuses = []string{"skipped"} },
			want:    ErrRejected,
			message: "skipped",
		},
		{
			name: "result status failure",
			fake: func(f *fakeDocling) {
				f.result["status"] = "failure"
				f.result["errors"] = []any{secret}
			},
			want:    ErrRejected,
			message: "failure",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDocling(t)
			tc.fake(fake)
			_, err := newTestClient(t, fake).Convert(context.Background(), ConvertRequest{
				FileName: "secret-source-name.pdf", Content: []byte("%PDF"),
			}, func() {})
			if err == nil {
				t.Fatal("Convert = nil, want an error")
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("Convert error = %v, want %v", err, tc.want)
			}
			if !strings.Contains(err.Error(), tc.message) {
				t.Errorf("error %q does not name %q", err, tc.message)
			}
			for _, forbidden := range []string{secret, "secret-source-name.pdf"} {
				if strings.Contains(err.Error(), forbidden) {
					t.Errorf("error %q carries %q, which must not reach a log", err, forbidden)
				}
			}
		})
	}
}

func TestConvertReturnsBlankMarkdownAsAnEmptySuccess(t *testing.T) {
	fake := newFakeDocling(t)
	fake.result["document"] = map[string]any{
		"md_content": " \n\t",
		"json_content": map[string]any{
			"body": map[string]any{"children": []any{}},
		},
	}

	result, err := newTestClient(t, fake).Convert(context.Background(), ConvertRequest{
		FileName: "source.pdf", Content: []byte("%PDF"),
	}, func() {})
	if err != nil {
		t.Fatalf("Convert = %v, want a blank conversion to succeed", err)
	}
	if strings.TrimSpace(result.Markdown) != "" {
		t.Errorf("Markdown = %q, want the blank text unchanged", result.Markdown)
	}
	if len(result.Document) == 0 {
		t.Error("Document is empty, want the DoclingDocument kept")
	}
}

func TestConvertFetchesAPartialSuccess(t *testing.T) {
	fake := newFakeDocling(t)
	fake.pollStatuses = []string{"partial_success"}
	fake.result["status"] = "partial_success"

	result, err := newTestClient(t, fake).Convert(context.Background(), ConvertRequest{
		FileName: "source.pdf", Content: []byte("%PDF"),
	}, func() {})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if result.Markdown != "# Hello\n\nWorld." {
		t.Errorf("Markdown = %q, want the partial success's text", result.Markdown)
	}
}

func TestConvertTreatsANetworkFailureAsRetryable(t *testing.T) {
	fake := newFakeDocling(t)
	fake.srv.Close()

	_, err := newTestClient(t, fake).Convert(context.Background(), ConvertRequest{
		FileName: "source.pdf", Content: []byte("%PDF"),
	}, func() {})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Convert error = %v, want ErrUnavailable for a network failure", err)
	}
}

func TestConvertStopsAtTheContextDeadline(t *testing.T) {
	fake := newFakeDocling(t)
	fake.pollStatuses = []string{"pending"}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	_, err := newTestClient(t, fake).Convert(ctx, ConvertRequest{
		FileName: "source.pdf", Content: []byte("%PDF"),
	}, func() {})
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Convert error = %v, want a retryable deadline error", err)
	}
}

func TestNewClientRejectsAnEmptyBaseURL(t *testing.T) {
	if _, err := NewClient(Config{}); err == nil {
		t.Fatal("NewClient(empty) = nil error, want the base URL rejected")
	}
}
