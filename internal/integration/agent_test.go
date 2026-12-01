//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/models/modeltest"
)

// agentToolCallPayload is the data body of a tool_call Answer Event.
type agentToolCallPayload struct {
	Step      int             `json:"step"`
	CallID    string          `json:"call_id"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

// agentToolResultPayload is the data body of a tool_result Answer Event.
type agentToolResultPayload struct {
	Step    int            `json:"step"`
	CallID  string         `json:"call_id"`
	Tool    string         `json:"tool"`
	Sources []citationView `json:"sources"`
	Error   string         `json:"error"`
}

// TestAgentAnswerCallsToolsOverIngestedDocuments is the end-to-end case for
// an Agent Answer: the chat role searches, reads the Document the search
// named, then answers with a source marker. The debug trace interleaves each
// chat call with the tool calls it asked for, and the citations point at real
// Chunks of the uploaded Document.
func TestAgentAnswerCallsToolsOverIngestedDocuments(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")

	documentID := tr.upload(t, alice, "thue.md",
		"# Thuế\n\nThuế TNCN là thuế thu nhập cá nhân. Mức giảm trừ gia cảnh là mười một triệu đồng mỗi tháng.\n")
	if got := tr.waitForIngest(t, alice, documentID); got.ParseStatus != "completed" {
		t.Fatalf("Document parse_status = %q (%q), want completed", got.ParseStatus, got.ParseError)
	}
	const query = "Thuế TNCN là gì?"
	tr.provider.Script(modeltest.HasTool("chunk_search"),
		modeltest.Call("chunk_search", `{"query":"Thuế TNCN"}`),
		modeltest.Call("document_read", `{"document_id":"`+documentID+`"}`),
		modeltest.Text("Thuế TNCN là thuế thu nhập cá nhân [1]."),
	)

	resp := tr.post(t, "/answer", alice, map[string]any{
		"query":            query,
		"mode":             "agent",
		"top_k":            5,
		"retrieval_config": map[string]any{"techniques": []string{"bm25"}},
		"debug":            true,
	})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /answer mode agent = %d %s, want 200", resp.StatusCode, body)
	}
	var answer answerView
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		t.Fatalf("decode /answer: %v", err)
	}
	if !answer.Success {
		t.Fatal("POST /answer answered success = false")
	}
	if !strings.Contains(answer.Data.Answer, "[1]") || answer.Data.FinishReason != "stop" {
		t.Errorf("answer = %q finish_reason = %q, want the cited answer with the model's reason",
			answer.Data.Answer, answer.Data.FinishReason)
	}
	if answer.Data.Debug == nil {
		t.Fatal("debug = nil, want the sources, trace and usage")
	}
	if len(answer.Data.Debug.Results) == 0 {
		t.Fatal("debug results = none, want the Chunks the tools surfaced")
	}
	surfaced := make(map[string]bool, len(answer.Data.Debug.Results))
	for i, result := range answer.Data.Debug.Results {
		if result.DocumentID != documentID {
			t.Errorf("result %d is from %s, want the uploaded Document %s", i, result.DocumentID, documentID)
		}
		surfaced[result.ChunkID] = true
	}
	if len(answer.Data.Citations) == 0 {
		t.Fatal("citations = none, want the cited source")
	}
	for i, citation := range answer.Data.Citations {
		if citation.Marker != 1 || !surfaced[citation.ChunkID] || citation.DocumentID != documentID {
			t.Errorf("citation %d = %+v, want source 1 of the surfaced Chunk", i, citation)
		}
	}

	var steps []string
	var tools []string
	for _, step := range answer.Data.Debug.Trace {
		steps = append(steps, step.Step)
		if step.Step == "agent_step" && step.Model != chatModel {
			t.Errorf("agent_step model = %q, want %q", step.Model, chatModel)
		}
		if step.Step == "tool_call" {
			tools = append(tools, step.Tool)
		}
	}
	wantSteps := []string{"agent_step", "tool_call", "agent_step", "tool_call", "agent_step"}
	if !slices.Equal(steps, wantSteps) {
		t.Errorf("trace steps = %v, want %v", steps, wantSteps)
	}
	if wantTools := []string{"chunk_search", "document_read"}; !slices.Equal(tools, wantTools) {
		t.Errorf("tool_call steps = %v, want %v", tools, wantTools)
	}
	if usage := answer.Data.Debug.Usage; usage.PromptTokens <= 0 || usage.CompletionTokens <= 0 ||
		usage.TotalTokens != usage.PromptTokens+usage.CompletionTokens {
		t.Errorf("usage = %+v, want every chat call summed", usage)
	}
}

// TestAgentAnswerNeverSurfacesAnotherPrincipalsRestrictedDocument is the
// Leakage case for Agent Answers: Alice asks about her own Document and its
// Chunks surface, then Bob asks the same scripted question, searches and tries
// to read Alice's Document by its ID. No tool result, citation or debug result
// of Bob's answer names Alice's Document or its Chunks, and the chat provider
// never receives its text.
func TestAgentAnswerNeverSurfacesAnotherPrincipalsRestrictedDocument(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")
	bob := tr.principalKey(t, "bob")

	const (
		query  = "Mã ra mắt là gì?"
		secret = "Mã ra mắt bí mật là 1234."
		public = "Mã ra mắt công khai là 5678."
	)
	aliceDocument := tr.upload(t, alice, "secret.md", "# Mật\n\n"+secret+"\n")
	bobDocument := tr.upload(t, bob, "bob.md", "# Công khai\n\n"+public+"\n")
	for _, doc := range []struct{ key, name, id string }{
		{alice, "Alice's Restricted Document", aliceDocument},
		{bob, "Bob's own Document", bobDocument},
	} {
		if got := tr.waitForIngest(t, doc.key, doc.id); got.ParseStatus != "completed" {
			t.Fatalf("%s parse_status = %q (%q), want completed", doc.name, got.ParseStatus, got.ParseError)
		}
	}

	// Alice reaches her own Document, so Bob's empty-handed answer below is
	// the Access List at work, not a search that never matched.
	tr.provider.Script(modeltest.HasTool("chunk_search"),
		modeltest.Call("chunk_search", `{"query":"Mã ra mắt"}`),
		modeltest.Text("Mã ra mắt bí mật là 1234 [1]."),
	)
	aliceResp := tr.post(t, "/answer", alice, map[string]any{
		"query":            query,
		"mode":             "agent",
		"retrieval_config": map[string]any{"techniques": []string{"bm25"}},
		"debug":            true,
	})
	if aliceResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(aliceResp.Body)
		t.Fatalf("Alice POST /answer = %d %s, want 200", aliceResp.StatusCode, body)
	}
	var aliceAnswer answerView
	if err := json.NewDecoder(aliceResp.Body).Decode(&aliceAnswer); err != nil {
		t.Fatalf("decode Alice's answer: %v", err)
	}
	if aliceAnswer.Data.Debug == nil || len(aliceAnswer.Data.Debug.Results) == 0 {
		t.Fatal("Alice's debug results = none, want her own Chunks")
	}
	aliceChunks := make(map[string]bool, len(aliceAnswer.Data.Debug.Results))
	for _, result := range aliceAnswer.Data.Debug.Results {
		if result.DocumentID != aliceDocument || !strings.Contains(result.Content, "1234") {
			t.Fatalf("Alice's result = %+v, want her own secret Document", result)
		}
		aliceChunks[result.ChunkID] = true
	}

	// Bob asks the same scripted question. Snapshot the provider's request
	// count so only Bob's calls are inspected.
	before := tr.provider.CallCount(modeltest.ChatCompletions)
	tr.provider.Script(modeltest.HasTool("chunk_search"),
		modeltest.Call("chunk_search", `{"query":"Mã ra mắt"}`),
		modeltest.Call("document_read", `{"document_id":"`+aliceDocument+`"}`),
		modeltest.Text("Mã ra mắt công khai là 5678 [1]."),
	)
	streamResp := tr.streamAnswer(t, context.Background(), bob, map[string]any{
		"query":            query,
		"mode":             "agent",
		"retrieval_config": map[string]any{"techniques": []string{"bm25"}},
		"debug":            true,
	})
	defer func() { _ = streamResp.Body.Close() }()
	if streamResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(streamResp.Body)
		t.Fatalf("Bob POST /answer = %d %s, want 200", streamResp.StatusCode, body)
	}
	frames := collectAnswerStream(t, streamResp.Body)

	var (
		toolCalls    int
		toolResults  int
		refusedReads int
		citations    []streamCitationPayload
		done         *streamDonePayload
	)
	for _, frame := range frames {
		switch frame.Event {
		case "tool_call":
			toolCalls++
			payload := decodeFrame[agentToolCallPayload](t, frame)
			if payload.Step == 1 {
				if payload.Tool != "chunk_search" || !strings.Contains(string(payload.Arguments), "Mã ra mắt") {
					t.Errorf("Bob's tool_call 1 = %+v, want the search for his own Document", payload)
				}
				continue
			}
			if payload.Step != 2 || payload.Tool != "document_read" ||
				!strings.Contains(string(payload.Arguments), aliceDocument) {
				t.Errorf("Bob's tool_call 2 = %+v, want the read of Alice's Document", payload)
			}
		case "tool_result":
			toolResults++
			payload := decodeFrame[agentToolResultPayload](t, frame)
			if payload.Tool == "document_read" {
				refusedReads++
				if payload.Error != "document not found" || len(payload.Sources) != 0 {
					t.Errorf("Bob's document_read = %+v, want the same not-found answer with no source", payload)
				}
				continue
			}
			for _, source := range payload.Sources {
				if aliceChunks[source.ChunkID] || source.DocumentID == aliceDocument {
					t.Errorf("Bob's tool_result names Alice's Chunk or Document: %+v", source)
				}
				if source.DocumentID != bobDocument {
					t.Errorf("tool_result source = %+v, want only Bob's Document", source)
				}
			}
		case "citation":
			citations = append(citations, decodeFrame[streamCitationPayload](t, frame))
		case "done":
			payload := decodeFrame[streamDonePayload](t, frame)
			done = &payload
		}
	}
	if toolCalls != 2 || toolResults != toolCalls {
		t.Fatalf("Bob's stream had %d tool_call and %d tool_result events, want the search and the refused read",
			toolCalls, toolResults)
	}
	if refusedReads != 1 {
		t.Errorf("Bob's document_read ran %d times, want the refused read", refusedReads)
	}
	if len(citations) == 0 {
		t.Fatal("Bob's stream had no citation event")
	}
	for _, citation := range citations {
		if aliceChunks[citation.ChunkID] || citation.DocumentID == aliceDocument {
			t.Errorf("Bob's citation names Alice's Chunk or Document: %+v", citation)
		}
		if citation.DocumentID != bobDocument {
			t.Errorf("citation = %+v, want only Bob's Document", citation)
		}
	}
	if done == nil || done.Debug == nil || len(done.Debug.Results) == 0 {
		t.Fatal("Bob's done carries no debug results")
	}
	for _, result := range done.Debug.Results {
		if aliceChunks[result.ChunkID] || result.DocumentID == aliceDocument {
			t.Errorf("Bob's debug result names Alice's Chunk or Document: %+v", result)
		}
		if result.DocumentID != bobDocument || !strings.Contains(result.Content, "5678") {
			t.Errorf("Bob's debug result = %+v, want his own Document", result)
		}
	}

	// The chat provider never saw Alice's text during Bob's turn: no tool result
	// or prompt leaked it. Bob's own scripted tool call names her Document ID,
	// so only the Chunk text is checked here.
	requests := tr.provider.Requests(modeltest.ChatCompletions)
	if before > len(requests) {
		t.Fatalf("provider requests = %d, want at least the %d before Bob's turn", len(requests), before)
	}
	for i, request := range requests[before:] {
		body := string(request.Body)
		if strings.Contains(body, secret) {
			t.Errorf("Bob's chat call %d carries Alice's Document text: %s", i, body)
		}
	}
}

// TestStreamedAgentAnswerReportsThinkAroundEachChatCall is the end-to-end
// case for an Agent Answer's progress: each chat call reports think around
// the tool events it asked for, and the answer still streams after them.
func TestStreamedAgentAnswerReportsThinkAroundEachChatCall(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")

	documentID := tr.upload(t, alice, "thue.md",
		"# Thuế\n\nThuế TNCN là thuế thu nhập cá nhân. Mức giảm trừ gia cảnh là mười một triệu đồng mỗi tháng.\n")
	if got := tr.waitForIngest(t, alice, documentID); got.ParseStatus != "completed" {
		t.Fatalf("Document parse_status = %q (%q), want completed", got.ParseStatus, got.ParseError)
	}
	const query = "Thuế TNCN là gì?"
	tr.provider.Script(modeltest.HasTool("chunk_search"),
		modeltest.Call("chunk_search", `{"query":"Thuế TNCN"}`),
		modeltest.Text("Thuế TNCN là thuế thu nhập cá nhân [1]."),
	)

	resp := tr.streamAnswer(t, context.Background(), alice, map[string]any{
		"query":            query,
		"mode":             "agent",
		"top_k":            5,
		"retrieval_config": map[string]any{"techniques": []string{"bm25"}},
	})
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /answer mode agent as a stream = %d %s, want 200", resp.StatusCode, body)
	}
	frames := collectAnswerStream(t, resp.Body)

	var (
		events        []string
		thinks        []streamProgressPayload
		searches      []streamProgressPayload
		toolCallIndex = -1
		toolResultAt  = -1
		firstSearchAt = -1
		firstTokenAt  = -1
		firstCitation = -1
		doneAt        = -1
	)
	for i, frame := range frames {
		events = append(events, frame.Event)
		switch frame.Event {
		case "progress":
			progress := decodeFrame[streamProgressPayload](t, frame)
			if progress.Step == "think" {
				thinks = append(thinks, progress)
			}
			if progress.Step == "search" {
				searches = append(searches, progress)
				if firstSearchAt < 0 {
					firstSearchAt = i
				}
			}
		case "tool_call":
			toolCallIndex = i
		case "tool_result":
			toolResultAt = i
		case "token":
			if firstTokenAt < 0 {
				firstTokenAt = i
			}
		case "citation":
			if firstCitation < 0 {
				firstCitation = i
			}
		case "done":
			doneAt = i
		}
	}
	if frames[0].Event != "started" || frames[len(frames)-1].Event != "done" {
		t.Fatalf("events = %v, want started first and done last", events)
	}
	if toolCallIndex < 0 || toolResultAt < 0 {
		t.Fatalf("events = %v, want the tool call and its result", events)
	}
	if toolCallIndex > toolResultAt {
		t.Errorf("tool_call at %d after tool_result at %d, want the call first", toolCallIndex, toolResultAt)
	}
	if len(thinks) != 4 {
		t.Fatalf("think progress = %+v, want think around each of the two chat calls", thinks)
	}
	for i, event := range thinks {
		wantStatus := "started"
		if i%2 == 1 {
			wantStatus = "finished"
		}
		if event.Status != wantStatus {
			t.Errorf("think %d = %+v, want %s", i, event, wantStatus)
		}
		wantStep := float64(i/2 + 1)
		if event.Detail["step"] != wantStep {
			t.Errorf("think %s detail.step = %v, want %v", event.Status, event.Detail["step"], wantStep)
		}
	}
	// chunk_search runs the shared retrieval service, so it reports a search
	// progress Answer Event between the tool call and its result.
	if len(searches) != 2 {
		t.Errorf("search progress = %+v, want started and finished inside chunk_search", searches)
	}
	if firstSearchAt < toolCallIndex || firstSearchAt > toolResultAt {
		t.Errorf("search progress at %d, want it between the tool call at %d and its result at %d",
			firstSearchAt, toolCallIndex, toolResultAt)
	}
	if firstTokenAt < 0 || firstCitation < 0 || doneAt < 0 {
		t.Fatalf("events = %v, want token, citation and done", events)
	}
	if thinks[3].Status != "finished" || firstTokenAt < toolResultAt {
		t.Errorf("token at %d, want it after the last think and the tool result", firstTokenAt)
	}
	if firstCitation < firstTokenAt || doneAt <= firstCitation {
		t.Errorf("token at %d, citation at %d, done at %d; want token then citation then done",
			firstTokenAt, firstCitation, doneAt)
	}
}
