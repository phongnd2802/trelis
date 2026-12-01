package docling

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The two ways a Docling conversion fails. A retryable failure is worth
// sending again: another attempt may reach a service that is up, or one that
// is no longer busy. A rejected conversion cannot be fixed by retrying the
// same bytes.
var (
	// ErrUnavailable means the request may succeed on another attempt: a
	// network error, a 5xx or 429 answer, or a context deadline.
	ErrUnavailable = errors.New("docling: service unavailable")
	// ErrRejected means docling-serve refused the Source File or its
	// conversion failed; the same bytes cannot succeed on a retry.
	ErrRejected = errors.New("docling: conversion rejected")
)

// maxResponseBytes bounds one JSON response. A DoclingDocument carries one
// record per text item, so a large Document is still a few megabytes.
const maxResponseBytes = 64 << 20

// Config configures a docling-serve client. The base URL is required; the
// other fields fall back to values that match docling-serve's defaults.
type Config struct {
	// BaseURL is the docling-serve origin, such as http://docling:5001.
	BaseURL string
	// OCREngine is the OCR engine docling-serve runs, such as easyocr.
	OCREngine string
	// OCRLang lists the OCR languages, such as en and vi.
	OCRLang []string
	// PollInterval is how often the async task status is polled. Zero uses
	// two seconds.
	PollInterval time.Duration
	// HTTPClient is the client used for every request; nil uses a plain
	// http.Client, so the caller's context decides the timeout.
	HTTPClient *http.Client
}

// Client converts Source Files through docling-serve's asynchronous API.
type Client struct {
	baseURL      string
	ocrEngine    string
	ocrLang      []string
	pollInterval time.Duration
	http         *http.Client
}

// NewClient returns a client for cfg. The config layer validates the URL,
// engine and languages; the client only refuses an empty base URL, because a
// client that cannot be reached would fail every Document.
func NewClient(cfg Config) (*Client, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, errors.New("docling: base URL is required")
	}
	interval := cfg.PollInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &Client{
		baseURL:      baseURL,
		ocrEngine:    cfg.OCREngine,
		ocrLang:      cfg.OCRLang,
		pollInterval: interval,
		http:         httpClient,
	}, nil
}

// ConvertRequest is one Source File to convert. FileName is used only as the
// multipart part's filename, which docling-serve needs to pick a parser; it
// must never reach a log or an error.
type ConvertRequest struct {
	FileName string
	Content  []byte
	// ForceOCR asks docling-serve to OCR every page instead of using a text
	// layer it finds. It is set when the file is a scan, and left off after
	// anydoc failed so Docling can decide.
	ForceOCR bool
}

// Result is a finished conversion: the Markdown to index and the
// DoclingDocument the layout map is aligned from. Markdown may be blank when
// OCR found no text; ingest then fails the Document as having no extractable
// text, exactly as it fails an empty one.
type Result struct {
	Markdown string
	Document json.RawMessage
}

// Convert submits req, polls the task until docling-serve reports success,
// and fetches the result. heartbeat, when set, runs once per status poll, so
// a Temporal activity can keep its heartbeat alive during a long OCR.
func (c *Client) Convert(ctx context.Context, req ConvertRequest, heartbeat func()) (*Result, error) {
	taskID, err := c.submit(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := c.wait(ctx, taskID, heartbeat); err != nil {
		return nil, err
	}
	return c.result(ctx, taskID)
}

// submit posts the file to the async endpoint and returns its task ID.
func (c *Client) submit(ctx context.Context, req ConvertRequest) (string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("files", req.FileName)
	if err != nil {
		return "", fmt.Errorf("%w: build request: %w", ErrUnavailable, err)
	}
	if _, err := part.Write(req.Content); err != nil {
		return "", fmt.Errorf("%w: build request: %w", ErrUnavailable, err)
	}
	// docling-serve 1.38.2 marks ocr_engine deprecated in favour of
	// ocr_preset, whose examples include the configured engine names
	// (easyocr, tesseract); ocr_preset is what the pinned image reads.
	fields := [][2]string{
		{"to_formats", "md"},
		{"to_formats", "json"},
		{"do_ocr", "true"},
		{"ocr_preset", c.ocrEngine},
	}
	if req.ForceOCR {
		fields = append(fields, [2]string{"force_ocr", "true"})
	}
	for _, field := range fields {
		if err := writer.WriteField(field[0], field[1]); err != nil {
			return "", fmt.Errorf("%w: build request: %w", ErrUnavailable, err)
		}
	}
	for _, lang := range c.ocrLang {
		if err := writer.WriteField("ocr_lang", lang); err != nil {
			return "", fmt.Errorf("%w: build request: %w", ErrUnavailable, err)
		}
	}
	if err := writer.Close(); err != nil {
		return "", fmt.Errorf("%w: build request: %w", ErrUnavailable, err)
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/v1/convert/file/async", &body)
	if err != nil {
		return "", fmt.Errorf("%w: build request: %w", ErrUnavailable, err)
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := c.http.Do(request)
	if err != nil {
		return "", fmt.Errorf("%w: submit: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := statusError("submit", resp.StatusCode); err != nil {
		return "", err
	}
	var answer struct {
		TaskID string `json:"task_id"`
	}
	if err := decodeJSON(resp.Body, &answer); err != nil {
		return "", fmt.Errorf("%w: submit response: %w", ErrUnavailable, err)
	}
	if strings.TrimSpace(answer.TaskID) == "" {
		return "", fmt.Errorf("%w: submit response has no task id", ErrUnavailable)
	}
	return answer.TaskID, nil
}

// wait polls the task status until it succeeds or fails. Every poll receives
// a heartbeat, so a conversion that takes minutes cannot time out as long as
// docling-serve keeps answering.
func (c *Client) wait(ctx context.Context, taskID string, heartbeat func()) error {
	for {
		if heartbeat != nil {
			heartbeat()
		}
		status, err := c.status(ctx, taskID)
		if err != nil {
			return err
		}
		switch status {
		case "success", "partial_success":
			// partial_success still has a usable result; the result status
			// decides whether it carries Markdown.
			return nil
		case "failure", "skipped":
			return fmt.Errorf("%w: task %s status %s", ErrRejected, taskID, status)
		}
		timer := time.NewTimer(c.pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("%w: polling task %s: %w", ErrUnavailable, taskID, ctx.Err())
		case <-timer.C:
		}
	}
}

// status reads one task status.
func (c *Client) status(ctx context.Context, taskID string) (string, error) {
	resp, err := c.get(ctx, "/v1/status/poll/"+url.PathEscape(taskID))
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := statusError("status", resp.StatusCode); err != nil {
		return "", err
	}
	var answer struct {
		Status string `json:"task_status"`
	}
	if err := decodeJSON(resp.Body, &answer); err != nil {
		return "", fmt.Errorf("%w: status response of task %s: %w", ErrUnavailable, taskID, err)
	}
	return answer.Status, nil
}

// result reads a finished conversion's Markdown and DoclingDocument.
func (c *Client) result(ctx context.Context, taskID string) (*Result, error) {
	resp, err := c.get(ctx, "/v1/result/"+url.PathEscape(taskID))
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := statusError("result", resp.StatusCode); err != nil {
		return nil, err
	}
	var answer struct {
		Document struct {
			Markdown     string          `json:"md_content"`
			DocumentJSON json.RawMessage `json:"json_content"`
		} `json:"document"`
		Status string `json:"status"`
	}
	if err := decodeJSON(resp.Body, &answer); err != nil {
		return nil, fmt.Errorf("%w: result response of task %s: %w", ErrUnavailable, taskID, err)
	}
	if answer.Status != "success" && answer.Status != "partial_success" {
		return nil, fmt.Errorf("%w: task %s result status %q", ErrRejected, taskID, answer.Status)
	}
	// Blank Markdown is a successful conversion that found no text, not a
	// rejection: ingest reports it as a Source File with no extractable text.
	return &Result{Markdown: answer.Document.Markdown, Document: answer.Document.DocumentJSON}, nil
}

// get issues one GET against path under the base URL.
func (c *Client) get(ctx context.Context, path string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build request: %w", ErrUnavailable, err)
	}
	resp, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrUnavailable, strings.TrimPrefix(path, "/"), err)
	}
	return resp, nil
}

// statusError classifies an HTTP status: 429 and 5xx are worth retrying, any
// other refusal is permanent. It never reads or includes the response body,
// which can echo the Source File.
func statusError(operation string, status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusTooManyRequests || status >= 500:
		return fmt.Errorf("%w: %s status %d", ErrUnavailable, operation, status)
	default:
		return fmt.Errorf("%w: %s status %d", ErrRejected, operation, status)
	}
}

// decodeJSON decodes one bounded JSON body.
func decodeJSON(r io.Reader, value any) error {
	return json.NewDecoder(io.LimitReader(r, maxResponseBytes)).Decode(value)
}
