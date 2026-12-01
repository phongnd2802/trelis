package service

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/sync/errgroup"

	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// techniqueRunner runs one technique over the readable Documents and returns
// its matches and the trace steps it took.
type techniqueRunner func(ctx context.Context, documentIDs []uuid.UUID, query string, depth int) ([]*types.ChunkMatch, []types.TraceStep, error)

// retrievalService answers a query with ranked Chunks. It resolves the
// caller's readable Documents first and passes that set into every search, so
// a Restricted Document is never returned or counted (ADR-0004). BM25's
// corpus statistics are shared across the whole index, so a Restricted
// Document can still shift a readable Chunk's score and rank (ADR-0009).
type retrievalService struct {
	documents interfaces.DocumentRepository
	chunks    interfaces.ChunkSearcher
	// embedder is nil when models.embedding is not configured, which makes
	// dense retrieval unavailable rather than silently returning nothing. BM25
	// needs no embedding model.
	embedder interfaces.Embedder
	// reranker is nil when models.rerank is not configured, which makes a
	// request naming rerank unavailable rather than silently skipping it.
	reranker interfaces.Reranker
	// chat is nil when models.chat is not configured, which makes a request
	// naming query_rewrite, query_decomposition or hyde unavailable rather
	// than searching with the raw follow-up, skipping the split or embedding
	// the query in place of a hypothetical answer. The stages share the one
	// role.
	chat interfaces.Generator
	// historyBudget bounds two things separately: the runes of Conversation
	// History turns kept verbatim, newest first and with the latest always
	// kept, and the runes of the summary that replaces the older turns, so the
	// rewrite prompt can carry up to about twice the budget.
	historyBudget int
	// runners maps every candidate Retrieval Technique this build implements
	// to the function that runs it. It is built once, so no request has to map
	// names to implementations again. Rerank has no runner: it reorders the
	// candidates the others found.
	runners map[types.RetrievalTechnique]techniqueRunner
}

// RetrievalServiceOption configures a retrieval service.
type RetrievalServiceOption func(*retrievalService)

// WithHistoryBudget sets the most runes of Conversation History turns kept
// verbatim (newest first, the latest always kept) and, separately, the most
// runes of the summary that replaces the older turns.
func WithHistoryBudget(budget int) RetrievalServiceOption {
	return func(s *retrievalService) { s.historyBudget = budget }
}

// NewRetrievalService returns the retrieval use case, with the Conversation
// History compaction its query_rewrite stage shares. embedder may be nil
// when no embedding model is configured; dense retrieval then answers a
// service-unavailable error, while BM25 still runs. reranker may be nil when
// no rerank model is configured; a request naming rerank then answers a
// service-unavailable error. chat may be nil when no chat model is
// configured; a request naming query_rewrite, query_decomposition or hyde
// then answers a service-unavailable error. opts set the Conversation History
// budget, which also bounds the history compaction an Agent Answer uses.
func NewRetrievalService(documents interfaces.DocumentRepository, chunks interfaces.ChunkSearcher,
	embedder interfaces.Embedder, reranker interfaces.Reranker, chat interfaces.Generator,
	opts ...RetrievalServiceOption,
) interfaces.RetrievalWithHistory {
	s := &retrievalService{documents: documents, chunks: chunks, embedder: embedder, reranker: reranker,
		chat: chat, historyBudget: types.ConversationHistoryBudgetDefault}
	for _, opt := range opts {
		opt(s)
	}
	s.runners = map[types.RetrievalTechnique]techniqueRunner{
		types.RetrievalTechniqueDense: s.runDense,
		types.RetrievalTechniqueBM25:  s.runBM25,
	}
	return s
}

// CheckConfig validates req and returns the service-unavailable error a real
// run would answer when a model role its config names is not configured,
// without searching anything or calling a model. Retrieve calls it first, and
// a streamed answer calls it before opening its stream, so those failures are
// the same JSON error as the JSON answer's instead of an event.
func (s *retrievalService) CheckConfig(req *types.RetrievalRequest) error {
	if err := req.Validate(); err != nil {
		return apperrors.NewValidationError(err.Error())
	}
	techniques := req.RetrievalConfig.Techniques
	if slices.Contains(techniques, types.RetrievalTechniqueDense) && s.embedder == nil {
		return apperrors.NewServiceUnavailableError(
			"dense retrieval needs models.embedding to be configured")
	}
	if req.RetrievalConfig.RewritesQuery() && s.chat == nil {
		return apperrors.NewServiceUnavailableError(
			"query rewrite needs models.chat to be configured")
	}
	if req.RetrievalConfig.DecomposesQuery() && s.chat == nil {
		return apperrors.NewServiceUnavailableError(
			"query decomposition needs models.chat to be configured")
	}
	if req.RetrievalConfig.UsesHyDE() && s.chat == nil {
		return apperrors.NewServiceUnavailableError(
			"HyDE needs models.chat to be configured")
	}
	if req.RetrievalConfig.Reranks() && s.reranker == nil {
		return apperrors.NewServiceUnavailableError(
			"rerank needs models.rerank to be configured")
	}
	return nil
}

// Retrieve validates req, resolves the caller's readable Documents and runs
// every candidate Retrieval Technique req names over them. One technique
// answers with its own score and rank; several run concurrently and their
// ranks are fused with Reciprocal Rank Fusion. When the config names
// query_decomposition, the chat role first splits the query into
// sub-questions and every technique runs for the original and each
// sub-question, all of their lists fused into one. When the config names
// hyde, each dense run first writes a hypothetical answer with the chat role
// and embeds that passage in place of its query. When the config also names
// rerank, the candidate pool (fused when there are several lists) is reordered
// by the rerank model against the original query. When it names parent_child,
// the ordered pool is replaced by the Parent Chunks its Chunks link to,
// several matched Chunks of one Parent Chunk collapse into the position of the
// best-ranked matched Chunk, and only then is the answer cut to top_k. Reads
// only, so no transaction is needed: the readable set is resolved on every
// request, never cached. A Principal who can read nothing still gets the trace
// of the steps that ran, with empty results, so the answer has the same shape
// as one that matched nothing.
func (s *retrievalService) Retrieve(ctx context.Context, req *types.RetrievalRequest) (result *types.RetrievalResult, err error) {
	ctx, span := tracing.Start(ctx, "retrieve")
	defer func() {
		if req.RetrievalConfig != nil {
			span.SetAttributes(attribute.StringSlice("trelis.retrieval.techniques",
				techniqueNames(req.RetrievalConfig.Techniques)))
		}
		if result != nil {
			span.SetAttributes(attribute.Int("trelis.retrieval.results", len(result.Results)))
			tracing.Output(span, retrieveOutputOf(result))
		}
		tracing.End(span, err)
	}()
	tracing.Input(span, retrieveInput{Query: req.Query})
	result, err = s.retrieve(ctx, req)
	return result, err
}

// retrieveInput is the retrieve step's input: the query before any rewrite.
type retrieveInput struct {
	Query string `json:"query"`
}

// retrieveOutput is the retrieve step's output: the query that was searched,
// the rewrite when one ran, and the Chunk ids and scores it found. It never
// carries the Chunk text, which the generation input already has.
type retrieveOutput struct {
	Query          string                `json:"query"`
	RewrittenQuery *string               `json:"rewritten_query,omitempty"`
	Results        []retrieveResultEntry `json:"results"`
}

// retrieveResultEntry is one Chunk the retrieval step returned.
type retrieveResultEntry struct {
	ChunkID uuid.UUID `json:"chunk_id"`
	Score   float64   `json:"score"`
}

// retrieveOutputOf builds the retrieve step's content from its result. An
// empty result list stays an empty JSON array.
func retrieveOutputOf(result *types.RetrievalResult) retrieveOutput {
	entries := make([]retrieveResultEntry, 0, len(result.Results))
	for _, chunk := range result.Results {
		entries = append(entries, retrieveResultEntry{ChunkID: chunk.ChunkID, Score: chunk.Score})
	}
	return retrieveOutput{Query: result.Query, RewrittenQuery: result.RewrittenQuery, Results: entries}
}

// techniqueNames renders the techniques one request named for the span's
// metadata attribute.
func techniqueNames(techniques []types.RetrievalTechnique) []string {
	names := make([]string, 0, len(techniques))
	for _, technique := range techniques {
		names = append(names, string(technique))
	}
	return names
}

// retrieve is the work Retrieve spans: validation, the first stages, the
// searches, fusion, rerank and parent expansion.
func (s *retrievalService) retrieve(ctx context.Context, req *types.RetrievalRequest) (*types.RetrievalResult, error) {
	principal, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.CheckConfig(req); err != nil {
		return nil, err
	}
	candidateTechniques := req.RetrievalConfig.CandidateTechniques()
	rewriteOn := req.RetrievalConfig.RewritesQuery()
	decomposeOn := req.RetrievalConfig.DecomposesQuery()
	hydeOn := req.RetrievalConfig.UsesHyDE()
	rerankOn := req.RetrievalConfig.Reranks()
	parentChildOn := req.RetrievalConfig.ExpandsParents()
	// Non-nil slices keep an empty answer as "results": [] rather than null.
	result := &types.RetrievalResult{
		Results: []types.RetrievedChunk{},
		Trace:   make([]types.TraceStep, 0, len(candidateTechniques)*2+4),
	}

	// A follow-up with history and query_rewrite calls the chat role once,
	// before any technique runs, and every technique then searches with the
	// standalone query. Without history there is nothing to resolve, so no
	// call and no step: the raw question is already standalone. When the older
	// turns no longer fit the budget, one earlier chat call compacts them into
	// a summary, so a long Conversation still rewrites from what it discussed.
	query := req.Query
	if rewriteOn && len(req.History) > 0 {
		history, err := s.CompactHistory(ctx, req.History)
		if err != nil {
			return nil, err
		}
		if history.Compacted() {
			step := history.Step
			step.Technique = types.RetrievalTechniqueQueryRewrite
			recordChatStep(result, step)
		}
		rewritten, step, err := s.rewriteQuery(ctx, req.Query, history.Turns, history.Summary)
		if err != nil {
			return nil, err
		}
		recordChatStep(result, step)
		result.RewrittenQuery = &rewritten
		query = rewritten
	}
	result.Query = query

	// query_decomposition calls the chat role once, after the rewrite so it
	// splits the query that will actually be searched. It needs no history,
	// so POST /retrieve measures it too. Fewer than two usable sub-questions
	// leaves only the original, but the step still records the call.
	queries := []string{query}
	decomposeStep := -1
	if decomposeOn {
		subQuestions, step, err := s.decomposeQuery(ctx, query)
		if err != nil {
			return nil, err
		}
		decomposeStep = recordChatStep(result, step)
		if len(subQuestions) > 1 {
			queries = append(queries, subQuestions...)
		}
	}

	documentIDs, err := s.documents.ListReadableDocumentIDs(ctx, principal.ID)
	if err != nil {
		return nil, fmt.Errorf("list readable documents: %w", err)
	}
	// One list fetches exactly top_k, as it always has. Fusion needs a deeper
	// pool per list so a Chunk that every list places low can still reach the
	// fused top_k; decomposition makes one technique several lists, so the
	// rule follows the number of lists, not techniques. Parent-child needs the
	// same depth without rerank, because collapsing several matched Chunks of
	// one Parent Chunk can empty as many places as it merges. Rerank needs a
	// pool of its own size to score before the cut.
	poolSize := *req.TopK
	depth := *req.TopK
	if len(queries)*len(candidateTechniques) > 1 {
		depth = max(depth, types.RetrievalFusionCandidates)
	}
	if parentChildOn && !rerankOn {
		depth = max(depth, types.RetrievalFusionCandidates)
		poolSize = max(poolSize, types.RetrievalFusionCandidates)
	}
	if rerankOn {
		poolSize = *req.RetrievalConfig.RerankCandidates
		depth = max(depth, poolSize)
	}
	runs, err := s.runTechniques(ctx, s.runnersFor(hydeOn), candidateTechniques,
		documentIDs, queries, depth)
	if err != nil {
		return nil, err
	}

	// One list per (query, technique) run, in query index then request order,
	// so both the trace and the k-th list of one technique are deterministic
	// even though the runs finish in any order. perQuery keeps each query's
	// own lists for its evidence; a decomposed run stamps every step of a run
	// with the query index it ran for.
	lists := make([]techniqueList, 0, len(runs))
	perQuery := make([][]techniqueList, len(queries))
	for i := range runs {
		run := &runs[i]
		if decomposeOn {
			queryIndex := run.queryIndex
			for j := range run.steps {
				run.steps[j].QueryIndex = &queryIndex
			}
		}
		// A run's only chat call is HyDE's hypothetical answer, so its usage
		// joins the first stages' chat total here.
		for j := range run.steps {
			if usage := run.steps[j].Usage; usage != nil {
				result.ChatUsage = result.ChatUsage.Add(*usage)
			}
		}
		list := techniqueList{technique: run.technique, matches: run.matches}
		lists = append(lists, list)
		perQuery[run.queryIndex] = append(perQuery[run.queryIndex], list)
		result.Trace = append(result.Trace, run.steps...)
	}
	if decomposeStep >= 0 {
		evidence := make([]types.QueryEvidence, len(queries))
		for i, queryText := range queries {
			evidence[i] = types.QueryEvidence{
				Query:    queryText,
				ChunkIDs: queryEvidence(perQuery[i], *req.RetrievalConfig.RRFK, *req.TopK),
			}
		}
		result.Trace[decomposeStep].Queries = &evidence
	}

	var pool []fusedChunk
	if len(lists) == 1 {
		pool = singleTechniqueChunks(lists[0].technique, lists[0].matches)
		if rerankOn && len(pool) > poolSize {
			pool = pool[:poolSize]
		}
	} else {
		start := time.Now()
		var distinct int
		pool, distinct = fuseRRF(lists, *req.RetrievalConfig.RRFK, poolSize)
		result.Trace = append(result.Trace, types.TraceStep{
			Step:       types.TraceStepFuse,
			Technique:  types.RetrievalTechniqueRRF,
			DurationMS: time.Since(start).Milliseconds(),
			Candidates: &distinct,
		})
	}
	var rerankProgress *types.Progress
	if rerankOn {
		rerankProgress = types.StartProgress(ctx, types.AnswerProgressStepRerank, nil)
		// The step finishes with the Chunks the answer actually keeps after
		// the cut to top_k, so it is reported at the function's successful
		// return, once the results are final.
		defer func() {
			kept := len(result.Results)
			rerankProgress.Finish(&types.AnswerProgressDetail{Sources: &kept})
		}()
		reranked, step, err := s.rerank(ctx, query, pool)
		if err != nil {
			rerankProgress.Fail()
			return nil, err
		}
		result.Trace = append(result.Trace, step)
		pool = reranked
	}
	if !parentChildOn {
		// Rerank returns its whole sorted pool, so the cut to top_k lives
		// here when there is no expansion to do first.
		if len(pool) > *req.TopK {
			pool = pool[:*req.TopK]
		}
		result.Results = retrievedChunks(pool)
		return result, nil
	}

	expanded, step, err := s.expandParents(ctx, documentIDs, pool, *req.TopK)
	if err != nil {
		if rerankProgress != nil {
			rerankProgress.Fail()
		}
		return nil, err
	}
	result.Trace = append(result.Trace, step)
	result.Results = expandedResults(expanded)
	return result, nil
}

// recordChatStep appends a first-stage chat step to result and adds its usage
// to the result's chat total, returning the step's trace index.
func recordChatStep(result *types.RetrievalResult, step types.TraceStep) int {
	result.Trace = append(result.Trace, step)
	if step.Usage != nil {
		result.ChatUsage = result.ChatUsage.Add(*step.Usage)
	}
	return len(result.Trace) - 1
}

// chatCall makes one non-streaming chat call for a first-stage query
// technique and returns its reply with the step skeleton that records the
// call: its step and technique, model, duration, usage and response model.
// prompt names the embedded prompt the call sends, so the model-call span
// carries its Prompt Version; only the call's own context is stamped. A nil
// reply is not an error; the caller decides what a missing reply means.
func (s *retrievalService) chatCall(ctx context.Context, step string, technique types.RetrievalTechnique,
	prompt string, turns []types.ChatTurn,
) (*types.ChatResponse, types.TraceStep, error) {
	model := s.chat.GetModelName()
	start := time.Now()
	reply, err := s.chat.Generate(tracing.WithPrompt(ctx, prompt), turns)
	if err != nil {
		return nil, types.TraceStep{}, err
	}
	traceStep := types.TraceStep{
		Step:       step,
		Technique:  technique,
		DurationMS: time.Since(start).Milliseconds(),
		Model:      model,
	}
	if reply != nil {
		usage := reply.Usage
		traceStep.Usage = &usage
		traceStep.ResponseModel = reply.ResponseModel
	}
	return reply, traceStep, nil
}

// rewriteQuery turns the latest question into one standalone query with the
// chat role, using history oldest first and the summary of any older turns
// that no longer fit the budget, and returns the query to search with and the
// trace step that records the call. The reply is trimmed; a blank or
// over-long reply falls back to the raw question, so a bad rewrite can never
// send an arbitrary string to a paid search. A provider failure keeps its own
// error, which the handler maps to 502 for a rejection and 500 otherwise, the
// same as the other model calls.
func (s *retrievalService) rewriteQuery(ctx context.Context, query string,
	history []types.ConversationTurn, summary string,
) (string, types.TraceStep, error) {
	progress := types.StartProgress(ctx, types.AnswerProgressStepRewriteQuery, nil)
	turns, err := rewriteTurns(history, query, summary)
	if err != nil {
		progress.Fail()
		return "", types.TraceStep{}, fmt.Errorf("build rewrite prompt: %w", err)
	}
	reply, step, err := s.chatCall(ctx, types.TraceStepRewriteQuery,
		types.RetrievalTechniqueQueryRewrite, promptRewrite, turns)
	if err != nil {
		progress.Fail()
		return "", types.TraceStep{}, fmt.Errorf("rewrite query: %w", err)
	}
	rewritten := query
	if reply != nil {
		if trimmed := strings.TrimSpace(reply.Content); trimmed != "" &&
			utf8.RuneCountInString(trimmed) <= types.RetrievalQueryMaxRunes {
			rewritten = trimmed
		}
	}
	progress.Finish(&types.AnswerProgressDetail{Query: rewritten})
	step.RewrittenQuery = rewritten
	return rewritten, step, nil
}

// CompactHistory prepares history for a prompt: the turns that fit the
// history budget are kept verbatim and the older ones are folded into one
// summary with the chat role. The returned step records that call and carries
// its usage; a history that fits leaves Step zero, so no caller records a
// step for a call that never ran. The step names no technique, because an
// Agent Answer runs no retrieval technique; the query_rewrite stage sets it
// on its copy before recording.
func (s *retrievalService) CompactHistory(ctx context.Context,
	history []types.ConversationTurn,
) (*types.CompactedHistory, error) {
	older, kept := splitHistory(history, s.historyBudget)
	compacted := &types.CompactedHistory{Turns: kept}
	if len(older) == 0 {
		return compacted, nil
	}
	progress := types.StartProgress(ctx, types.AnswerProgressStepCompactHistory, nil)
	summary, step, err := s.summarizeHistory(ctx, older)
	if err != nil {
		progress.Fail()
		return nil, err
	}
	progress.Finish(nil)
	compacted.Summary = summary
	compacted.Step = step
	return compacted, nil
}

// summarizeHistory folds the older turns that no longer fit the history
// budget into one summary with the chat role, and returns the summary with the
// trace step that records the call. The reply is trimmed and the summary is
// cut to the budget's length; a nil or blank reply leaves no summary, so the
// prompt carries only the kept turns. A provider failure keeps its own error,
// mapped like the other model calls.
func (s *retrievalService) summarizeHistory(ctx context.Context,
	older []types.ConversationTurn,
) (string, types.TraceStep, error) {
	turns, err := compactTurns(older)
	if err != nil {
		return "", types.TraceStep{}, fmt.Errorf("build compaction prompt: %w", err)
	}
	reply, step, err := s.chatCall(ctx, types.TraceStepCompactHistory, "", promptCompact, turns)
	if err != nil {
		return "", types.TraceStep{}, fmt.Errorf("compact history: %w", err)
	}
	summary := ""
	if reply != nil {
		summary = cutRunes(reply.Content, s.historyBudget)
	}
	compacted := len(older)
	step.Summary = summary
	step.CompactedTurns = &compacted
	return summary, step, nil
}

// splitHistory splits history into the older turns that no longer fit budget
// and the turns kept verbatim, both oldest first. A turn costs what the
// rewrite prompt carries for it: its question and its answer truncated to
// ConversationAnswerMaxRunes runes. Turns are kept newest first while the running
// total stays within budget, and the latest turn is always kept, even when it
// alone exceeds the budget. The summary of the older turns is cut separately,
// so this budget bounds the kept turns, not the whole rewrite prompt.
func splitHistory(history []types.ConversationTurn, budget int) (older, kept []types.ConversationTurn) {
	firstKept := len(history)
	total := 0
	for i := len(history) - 1; i >= 0; i-- {
		turn := history[i]
		cost := utf8.RuneCountInString(turn.Question) + utf8.RuneCountInString(turn.PromptAnswer())
		if i < len(history)-1 && total+cost > budget {
			break
		}
		total += cost
		firstKept = i
	}
	return history[:firstKept], history[firstKept:]
}

// decomposeQuery splits query into sub-questions with the chat role and
// returns the usable ones with the trace step that records the call. It never
// returns the original among them: the caller searches the original itself.
// A nil reply or a reply with no usable entry leaves the list empty, so only
// the original runs while the step still records the call; a provider
// failure keeps its own error, mapped like the other model calls.
func (s *retrievalService) decomposeQuery(ctx context.Context, query string) ([]string, types.TraceStep, error) {
	progress := types.StartProgress(ctx, types.AnswerProgressStepDecomposeQuery, nil)
	turns, err := decomposeTurns(query)
	if err != nil {
		progress.Fail()
		return nil, types.TraceStep{}, fmt.Errorf("build decomposition prompt: %w", err)
	}
	reply, step, err := s.chatCall(ctx, types.TraceStepDecomposeQuery,
		types.RetrievalTechniqueQueryDecomposition, promptDecompose, turns)
	if err != nil {
		progress.Fail()
		return nil, types.TraceStep{}, fmt.Errorf("decompose query: %w", err)
	}
	var subQuestions []string
	if reply != nil {
		subQuestions = parseSubQuestions(reply.Content, query)
	}
	count := len(subQuestions)
	progress.Finish(&types.AnswerProgressDetail{SubQuestions: &count})
	return subQuestions, step, nil
}

// techniqueRun is one (query, technique) run's matches and trace steps. The
// returned runs are in query index then request order, so the trace is
// deterministic even though the runs finish in any order.
type techniqueRun struct {
	queryIndex int
	technique  types.RetrievalTechnique
	matches    []*types.ChunkMatch
	steps      []types.TraceStep
}

// runnersFor returns the candidate runners one request needs. With HyDE on,
// the dense runner embeds a hypothetical answer instead, so the
// techniqueRunner signature carries no flag the other runners would ignore.
func (s *retrievalService) runnersFor(hydeOn bool) map[types.RetrievalTechnique]techniqueRunner {
	if !hydeOn {
		return s.runners
	}
	runners := make(map[types.RetrievalTechnique]techniqueRunner, len(s.runners))
	for technique, runner := range s.runners {
		runners[technique] = runner
	}
	runners[types.RetrievalTechniqueDense] = s.runDenseHyDE
	return runners
}

// runTechniques runs every (query, technique) pair concurrently over the same
// readable set and the same candidate depth. The answer is ordered by query
// index, then the technique's request order. Any run's error fails the
// request; the caller stamps the query index on a decomposed run's steps.
func (s *retrievalService) runTechniques(ctx context.Context, available map[types.RetrievalTechnique]techniqueRunner,
	techniques []types.RetrievalTechnique, documentIDs []uuid.UUID, queries []string, depth int,
) ([]techniqueRun, error) {
	// Resolve every runner before starting a goroutine, so an unknown
	// technique fails without leaving goroutines writing to a slice nobody
	// waits for.
	runners := make(map[types.RetrievalTechnique]techniqueRunner, len(techniques))
	for _, technique := range techniques {
		run, ok := available[technique]
		if !ok {
			return nil, fmt.Errorf("no runner for retrieval technique %q", technique)
		}
		runners[technique] = run
	}
	type job struct {
		queryIndex int
		technique  types.RetrievalTechnique
		runner     techniqueRunner
	}
	jobs := make([]job, 0, len(queries)*len(techniques))
	runs := make([]techniqueRun, 0, len(queries)*len(techniques))
	for queryIndex := range queries {
		for _, technique := range techniques {
			jobs = append(jobs, job{queryIndex: queryIndex, technique: technique, runner: runners[technique]})
			runs = append(runs, techniqueRun{queryIndex: queryIndex, technique: technique})
		}
	}
	group, groupCtx := errgroup.WithContext(ctx)
	for i := range jobs {
		group.Go(func() error {
			matches, steps, err := jobs[i].runner(groupCtx, documentIDs, queries[jobs[i].queryIndex], depth)
			if err != nil {
				return err
			}
			runs[i].matches, runs[i].steps = matches, steps
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return runs, nil
}

// runDense embeds text and ranks the readable Chunks by cosine similarity,
// returning the embed and search steps. A plain dense run passes the query;
// a HyDE run passes the hypothetical answer instead.
func (s *retrievalService) runDense(ctx context.Context, documentIDs []uuid.UUID, text string,
	depth int,
) ([]*types.ChunkMatch, []types.TraceStep, error) {
	technique := string(types.RetrievalTechniqueDense)
	progress := types.StartProgress(ctx, types.AnswerProgressStepSearch,
		&types.AnswerProgressDetail{Technique: technique})
	model := s.embedder.GetModelName()
	start := time.Now()
	vectors, err := s.embedder.Embed(ctx, []string{text})
	if err != nil {
		progress.Fail()
		return nil, nil, fmt.Errorf("embed query: %w", err)
	}
	if len(vectors) != 1 {
		progress.Fail()
		return nil, nil, fmt.Errorf("embedding model returned %d vectors for one query", len(vectors))
	}
	steps := []types.TraceStep{{
		Step:       types.TraceStepEmbedQuery,
		Technique:  types.RetrievalTechniqueDense,
		DurationMS: time.Since(start).Milliseconds(),
		Model:      model,
	}}

	start = time.Now()
	matches, err := s.chunks.SearchDense(ctx, documentIDs, vectors[0], model, depth)
	if err != nil {
		progress.Fail()
		return nil, nil, fmt.Errorf("search dense chunks: %w", err)
	}
	candidates := len(matches)
	steps = append(steps, types.TraceStep{
		Step:       types.TraceStepSearch,
		Technique:  types.RetrievalTechniqueDense,
		DurationMS: time.Since(start).Milliseconds(),
		Candidates: &candidates,
	})
	sources := len(matches)
	progress.Finish(&types.AnswerProgressDetail{Technique: technique, Sources: &sources})
	return matches, steps, nil
}

// runDenseHyDE asks the chat role for a hypothetical answer and has dense
// retrieval embed that passage instead of the query, returning the
// hypothetical, embed and search steps in that order.
func (s *retrievalService) runDenseHyDE(ctx context.Context, documentIDs []uuid.UUID, query string,
	depth int,
) ([]*types.ChunkMatch, []types.TraceStep, error) {
	hypothetical, step, err := s.generateHypothetical(ctx, query)
	if err != nil {
		return nil, nil, err
	}
	matches, steps, err := s.runDense(ctx, documentIDs, hypothetical, depth)
	if err != nil {
		return nil, nil, err
	}
	return matches, append([]types.TraceStep{step}, steps...), nil
}

// generateHypothetical asks the chat role for a hypothetical answer to query,
// written as it would appear in a document, and returns the text to embed
// with the trace step that records the call. The reply is trimmed; a nil or
// blank reply falls back to the query and an over-long one is cut to
// RetrievalQueryMaxRunes runes, so the embedding call never receives an
// arbitrary string. A provider failure keeps its own error, mapped like the
// other model calls.
func (s *retrievalService) generateHypothetical(ctx context.Context,
	query string,
) (string, types.TraceStep, error) {
	progress := types.StartProgress(ctx, types.AnswerProgressStepHyDE, nil)
	turns, err := hydeTurns(query)
	if err != nil {
		progress.Fail()
		return "", types.TraceStep{}, fmt.Errorf("build hypothetical prompt: %w", err)
	}
	reply, step, err := s.chatCall(ctx, types.TraceStepGenerateHypothetical,
		types.RetrievalTechniqueHyDE, promptHyDE, turns)
	if err != nil {
		progress.Fail()
		return "", types.TraceStep{}, fmt.Errorf("generate hypothetical: %w", err)
	}
	hypothetical := query
	if reply != nil {
		if trimmed := cutRunes(reply.Content, types.RetrievalQueryMaxRunes); trimmed != "" {
			hypothetical = trimmed
		}
	}
	progress.Finish(nil)
	step.Hypothetical = hypothetical
	return hypothetical, step, nil
}

// runBM25 ranks the readable Chunks by pg_search's BM25 score, with no
// embedding call, and returns the search step.
func (s *retrievalService) runBM25(ctx context.Context, documentIDs []uuid.UUID, query string,
	depth int,
) ([]*types.ChunkMatch, []types.TraceStep, error) {
	technique := string(types.RetrievalTechniqueBM25)
	progress := types.StartProgress(ctx, types.AnswerProgressStepSearch,
		&types.AnswerProgressDetail{Technique: technique})
	start := time.Now()
	matches, err := s.chunks.SearchBM25(ctx, documentIDs, query, depth)
	if err != nil {
		progress.Fail()
		return nil, nil, fmt.Errorf("search bm25 chunks: %w", err)
	}
	candidates := len(matches)
	sources := len(matches)
	progress.Finish(&types.AnswerProgressDetail{Technique: technique, Sources: &sources})
	return matches, []types.TraceStep{{
		Step:       types.TraceStepSearch,
		Technique:  types.RetrievalTechniqueBM25,
		DurationMS: time.Since(start).Milliseconds(),
		Candidates: &candidates,
	}}, nil
}

// fusedChunk is one Chunk after fusion: the Chunk, its Parent Chunk when it
// has one, the score that orders it, and the score and 1-based rank every
// list that carried it gave it.
type fusedChunk struct {
	chunk    *types.Chunk
	parentID *uuid.UUID
	score    float64
	scores   map[types.RetrievalTechnique]float64
	ranks    map[types.RetrievalTechnique]int
}

// singleTechniqueChunks turns one technique's matches into fusedChunks in the
// order the repository returned them, each with that technique's own score and
// 1-based rank. A one-technique answer therefore keeps its score and order
// while sharing the result shape fusion uses.
func singleTechniqueChunks(technique types.RetrievalTechnique, matches []*types.ChunkMatch) []fusedChunk {
	out := make([]fusedChunk, 0, len(matches))
	for i, match := range matches {
		out = append(out, fusedChunk{
			chunk:    match.Chunk,
			parentID: match.ParentID,
			score:    match.Score,
			scores:   map[types.RetrievalTechnique]float64{technique: match.Score},
			ranks:    map[types.RetrievalTechnique]int{technique: i + 1},
		})
	}
	return out
}

// retrievedChunk renders one fused entry as a result.
func retrievedChunk(entry fusedChunk) types.RetrievedChunk {
	return types.RetrievedChunk{
		ChunkID:       entry.chunk.ID,
		DocumentID:    entry.chunk.DocumentID,
		Seq:           entry.chunk.Seq,
		Content:       entry.chunk.Content,
		ContextHeader: entry.chunk.ContextHeader,
		Score:         entry.score,
		Scores:        entry.scores,
		Ranks:         entry.ranks,
	}
}

// retrievedChunks renders fusedChunks as the answer's results, in their
// current order.
func retrievedChunks(chunks []fusedChunk) []types.RetrievedChunk {
	out := make([]types.RetrievedChunk, 0, len(chunks))
	for _, entry := range chunks {
		out = append(out, retrievedChunk(entry))
	}
	return out
}

// parentExpansion is one parent_child result: the best matching child, the
// Parent Chunk that supplies the content (nil when the child stands alone),
// and every child that collapsed into it in rank order.
type parentExpansion struct {
	entry   fusedChunk
	parent  *types.ParentChunk
	matched []uuid.UUID
}

// expandParents replaces each Chunk in pool with its Parent Chunk, collapses
// several Chunks of one Parent Chunk into the first (best) one's position, and
// cuts the collapsed list to topK. A Chunk with no Parent Chunk, or one whose
// Parent Chunk is no longer there, stands alone. The returned step names the
// children behind every returned result; its candidate count is the results
// before the cut, so a caller can see what the cut removed.
func (s *retrievalService) expandParents(ctx context.Context, documentIDs []uuid.UUID,
	pool []fusedChunk, topK int,
) ([]parentExpansion, types.TraceStep, error) {
	start := time.Now()
	parents := make(map[uuid.UUID]*types.ParentChunk)
	// A fallback-only pool has nothing to look up, so it costs no query.
	if parentIDs := distinctParentIDs(pool); len(parentIDs) > 0 {
		found, err := s.chunks.ListParentChunks(ctx, documentIDs, parentIDs)
		if err != nil {
			return nil, types.TraceStep{}, fmt.Errorf("list parent chunks: %w", err)
		}
		for _, parent := range found {
			parents[parent.ID] = parent
		}
	}
	expanded := collapseParents(pool, parents)
	candidates := len(expanded)
	if len(expanded) > topK {
		expanded = expanded[:topK]
	}
	expandedTrace := parentExpansions(expanded)
	step := types.TraceStep{
		Step:       types.TraceStepExpandParents,
		Technique:  types.RetrievalTechniqueParentChild,
		DurationMS: time.Since(start).Milliseconds(),
		Candidates: &candidates,
		Expanded:   &expandedTrace,
	}
	return expanded, step, nil
}

// distinctParentIDs returns the Parent Chunk IDs pool's Chunks link to, in
// first-match order, without duplicates.
func distinctParentIDs(pool []fusedChunk) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{}, len(pool))
	ids := make([]uuid.UUID, 0, len(pool))
	for _, entry := range pool {
		if entry.parentID == nil {
			continue
		}
		if _, ok := seen[*entry.parentID]; ok {
			continue
		}
		seen[*entry.parentID] = struct{}{}
		ids = append(ids, *entry.parentID)
	}
	return ids
}

// collapseParents walks pool in rank order and keeps one expansion per Parent
// Chunk at its best child's position; a child with no parent, or whose parent
// is missing from parents, stands alone.
func collapseParents(pool []fusedChunk, parents map[uuid.UUID]*types.ParentChunk) []parentExpansion {
	expanded := make([]parentExpansion, 0, len(pool))
	position := make(map[uuid.UUID]int, len(pool))
	for _, entry := range pool {
		var parent *types.ParentChunk
		if entry.parentID != nil {
			parent = parents[*entry.parentID]
		}
		if parent != nil {
			if i, ok := position[parent.ID]; ok {
				expanded[i].matched = append(expanded[i].matched, entry.chunk.ID)
				continue
			}
			position[parent.ID] = len(expanded)
		}
		expanded = append(expanded, parentExpansion{
			entry:   entry,
			parent:  parent,
			matched: []uuid.UUID{entry.chunk.ID},
		})
	}
	return expanded
}

// expandedResults renders parent_child expansions as the answer's results:
// ids, score, scores and ranks from the best-ranked matched Chunk, content
// and context header from the Parent Chunk when there is one.
func expandedResults(expanded []parentExpansion) []types.RetrievedChunk {
	out := make([]types.RetrievedChunk, 0, len(expanded))
	for _, expansion := range expanded {
		result := retrievedChunk(expansion.entry)
		if expansion.parent != nil {
			result.Content = expansion.parent.Content
			result.ContextHeader = expansion.parent.ContextHeader
			parentID := expansion.parent.ID
			result.ParentChunkID = &parentID
		}
		out = append(out, result)
	}
	return out
}

// parentExpansions renders the trace entries for expansions, one per result
// in result order.
func parentExpansions(expanded []parentExpansion) []types.ParentExpansion {
	out := make([]types.ParentExpansion, 0, len(expanded))
	for _, expansion := range expanded {
		entry := types.ParentExpansion{
			ChunkID:         expansion.entry.chunk.ID,
			MatchedChunkIDs: expansion.matched,
		}
		if expansion.parent != nil {
			parentID := expansion.parent.ID
			entry.ParentChunkID = &parentID
		}
		out = append(out, entry)
	}
	return out
}

// rerank orders the candidate pool by the rerank model's score, adds that
// score and 1-based rank beside the first stage's, and returns the whole
// sorted pool. The caller cuts to top_k, after parent-child expansion when
// that stage runs, so collapsing siblings still sees every scored Chunk. Ties
// order by Chunk ID, the same way the other stages break them. An empty pool
// makes no model call but still records the step, so the answer keeps its
// shape.
func (s *retrievalService) rerank(ctx context.Context, query string,
	pool []fusedChunk,
) ([]fusedChunk, types.TraceStep, error) {
	poolSize := len(pool)
	step := types.TraceStep{
		Step:       types.TraceStepRerank,
		Technique:  types.RetrievalTechniqueRerank,
		Candidates: &poolSize,
	}
	if poolSize == 0 {
		return pool, step, nil
	}
	texts := make([]string, poolSize)
	for i, entry := range pool {
		texts[i] = chunkText(entry.chunk)
	}
	model := s.reranker.GetModelName()
	start := time.Now()
	scores, err := s.reranker.Rerank(ctx, query, texts)
	step.DurationMS = time.Since(start).Milliseconds()
	step.Model = model
	if err != nil {
		return nil, types.TraceStep{}, fmt.Errorf("rerank candidates: %w", err)
	}
	if len(scores) != poolSize {
		return nil, types.TraceStep{}, fmt.Errorf("rerank model returned %d scores for %d candidates", len(scores), poolSize)
	}
	for i := range pool {
		pool[i].score = scores[i]
		pool[i].scores[types.RetrievalTechniqueRerank] = scores[i]
	}
	slices.SortFunc(pool, func(a, b fusedChunk) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		return bytes.Compare(a.chunk.ID[:], b.chunk.ID[:])
	})
	for i := range pool {
		pool[i].ranks[types.RetrievalTechniqueRerank] = i + 1
	}
	return pool, step, nil
}

// techniqueList is one ranked list of matches and the technique that produced
// it. One technique can have several lists when query decomposition searched
// with several queries.
type techniqueList struct {
	technique types.RetrievalTechnique
	matches   []*types.ChunkMatch
}

// fuseRRF combines ranked lists with Reciprocal Rank Fusion: a Chunk's score
// is the sum over every list that carries it of 1/(k+rank), with 1-based
// ranks, so a Chunk missing from a list gets nothing from it. One technique's
// score and rank are the best (lowest) rank it gave the Chunk in any list,
// with that list's score. It returns the fused list cut to topK and the
// number of distinct Chunks fused before the cut. The order is fused score
// descending, then Chunk ID ascending, so equal scores keep a deterministic
// order.
func fuseRRF(lists []techniqueList, k, topK int) ([]fusedChunk, int) {
	byChunk := make(map[uuid.UUID]*fusedChunk)
	for _, list := range lists {
		for i, match := range list.matches {
			entry, ok := byChunk[match.Chunk.ID]
			if !ok {
				entry = &fusedChunk{
					chunk:    match.Chunk,
					parentID: match.ParentID,
					scores:   make(map[types.RetrievalTechnique]float64, len(lists)),
					ranks:    make(map[types.RetrievalTechnique]int, len(lists)),
				}
				byChunk[match.Chunk.ID] = entry
			}
			rank := i + 1
			if best, ok := entry.ranks[list.technique]; !ok || rank < best {
				entry.scores[list.technique] = match.Score
				entry.ranks[list.technique] = rank
			}
			entry.score += 1 / float64(k+rank)
		}
	}

	distinct := len(byChunk)
	out := make([]fusedChunk, 0, distinct)
	for _, entry := range byChunk {
		out = append(out, *entry)
	}
	slices.SortFunc(out, func(a, b fusedChunk) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		return bytes.Compare(a.chunk.ID[:], b.chunk.ID[:])
	})
	if len(out) > topK {
		out = out[:topK]
	}
	return out, distinct
}

// queryEvidence returns the IDs of the Chunks one query found on its own: its
// technique lists fused with Reciprocal Rank Fusion when it ran more than one,
// otherwise its single list, cut to topK. It is taken before the global
// fusion, rerank and parent expansion, so a decomposed trace can show what
// each sub-question contributed.
func queryEvidence(lists []techniqueList, k, topK int) []uuid.UUID {
	if len(lists) == 1 {
		ids := make([]uuid.UUID, 0, min(len(lists[0].matches), topK))
		for _, match := range lists[0].matches {
			if len(ids) == topK {
				break
			}
			ids = append(ids, match.Chunk.ID)
		}
		return ids
	}
	fused, _ := fuseRRF(lists, k, topK)
	ids := make([]uuid.UUID, 0, len(fused))
	for _, entry := range fused {
		ids = append(ids, entry.chunk.ID)
	}
	return ids
}
