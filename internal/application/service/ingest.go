package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/application/service/file"
	"github.com/phongnd2802/trelis/internal/chunker"
	"github.com/phongnd2802/trelis/internal/db"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// ingestService implements IngestService over the Document and Chunk
// repositories, the object store, a parser and an embedding model. It owns
// the transactions that commit a Document's Chunks and their embeddings
// together with its status (ADR-0007).
type ingestService struct {
	store     db.Store
	documents interfaces.DocumentRepository
	chunks    interfaces.ChunkRepository
	events    interfaces.IngestEventRepository
	files     interfaces.FileService
	parser    interfaces.DocumentParser
	// splitter is the tier, sizes and parent-child mode ingest runs.
	splitter chunker.SplitterConfig
	// embedder is nil when models.embedding is not configured, which makes
	// EmbedBatch fail with a *types.EmbeddingUnconfiguredError.
	embedder interfaces.Embedder
	// figures is the repository the parse stores Figures through; figureSettings
	// says whether a parse selects Figures at all and with which limits.
	figures        interfaces.FigureRepository
	figureSettings FigureSettings
	// converter turns a Source File the parser cannot index into Markdown and
	// a page layout. A nil converter disables the fallback, so an unreadable
	// Source File fails with "OCR not configured" instead of waiting for a
	// converter that is not configured.
	converter interfaces.SourceConverter
}

// IngestOption configures the ingest service.
type IngestOption func(*ingestService)

// WithSourceConverter sets the fallback converter ingest runs for a Source
// File the parser cannot index. It is generic, so a second converter such as
// a VLM step needs no new service code. Setting one enables the fallback;
// leaving it unset disables it.
func WithSourceConverter(converter interfaces.SourceConverter) IngestOption {
	return func(s *ingestService) {
		s.converter = converter
	}
}

// WithFigures makes the parse activity store the images it keeps as Figures
// and replace the Document's Figure rows in the transaction that commits its
// Chunks (ADR-0006).
func WithFigures(figures interfaces.FigureRepository, settings FigureSettings) IngestOption {
	return func(s *ingestService) {
		s.figures = figures
		s.figureSettings = settings
	}
}

// NewIngestService returns the use cases the ingest activities run. embedder
// may be nil when no embedding model is configured. splitter carries the
// chunking settings; a zero value splits with the chunker defaults. events
// records the progress a client follows over GET /documents/{id}/events.
func NewIngestService(store db.Store, documents interfaces.DocumentRepository,
	chunks interfaces.ChunkRepository, events interfaces.IngestEventRepository,
	files interfaces.FileService, parser interfaces.DocumentParser,
	embedder interfaces.Embedder, splitter chunker.SplitterConfig,
	opts ...IngestOption,
) interfaces.IngestService {
	s := &ingestService{store: store, documents: documents, chunks: chunks, events: events,
		files: files, parser: parser, embedder: embedder, splitter: splitter}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// ParseAndChunk parses one upload of a Document's Source File, splits the
// Markdown into Chunks and, in one transaction, replaces the Document's
// Chunks and Parent Chunks, records the parser that produced the Markdown and
// leaves it processing. It stores the parsed Markdown at file.MarkdownKey, so
// a reader can map a Chunk's offsets back onto the exact text they index; the
// bytes are written only once the split has Chunks, and a retry overwrites
// the same key. It leaves the Document processing for the embed batches;
// Complete marks it completed once every Chunk has a vector. It returns the
// full chunking report — counts and the tier chain the splitter chose — or
// the reason the Source File needs the fallback converter, storing nothing in
// that case, and records parse_started for attempt before it starts and
// parse_finished in the transaction that commits the Chunks; each event is
// committed only while uploadID is still the Document's current upload. With
// parent-child mode off only the Chunks are stored; with it on the Parent
// Chunks are stored as well but never embedded.
//
// converted, when set, names the Markdown a fallback converter stored under
// this upload; it is read instead of parsing the Source File and then takes
// exactly the same path, with each Chunk's Pages set from the layout object
// the converter wrote. A *types.UnparseableError means the Source File cannot
// be turned into text, a *types.DocumentNotFoundError means the row is gone
// and a *types.SupersededUploadError means a newer upload owns it; none can
// be fixed by retrying. A storage or database failure is not, so the activity
// retries it.
//
// With Figures on, the images the parser kept become Figures: their links
// are rewritten before the split, their objects are written once it has
// Chunks, and then their rows are replaced in the same transaction as the
// Chunks. The workflow and its activity list do not change, so no
// workflow.GetVersion is needed. A retry rebuilds the same keys and IDs and
// overwrites them, and a replaced upload's objects go with its prefix, in
// DeleteSupersededUploads and the Document delete cleanup alike.
func (s *ingestService) ParseAndChunk(ctx context.Context, documentID, uploadID uuid.UUID,
	attempt int, converted *types.ConvertedSource,
) (types.ChunkingResult, error) {
	doc, err := s.documents.GetDocumentByID(ctx, documentID)
	if err != nil {
		return types.ChunkingResult{}, ingestDocumentError(err)
	}
	// Checking before reading the Source File avoids a parse for an upload
	// that a re-upload already replaced. The row can still change after this
	// read; the commit-time guard is what decides.
	if err := currentUploadError(doc.UploadID, uploadID); err != nil {
		return types.ChunkingResult{}, err
	}
	err = s.store.ExecTx(ctx, func(ctx context.Context) error {
		if err := s.appendEvent(ctx, documentID, uploadID, types.IngestEventParseStarted,
			types.ParseStartedDetail{Attempt: attempt}); err != nil {
			return err
		}
		return s.documents.SetParseStatus(ctx, documentID, types.ParseStatusProcessing, "")
	})
	if err != nil {
		return types.ChunkingResult{}, ingestDocumentError(err)
	}

	result, err := s.parseSource(ctx, doc, converted)
	if err != nil {
		var needs *types.NeedsConversionError
		if errors.As(err, &needs) {
			if s.converter == nil {
				return types.ChunkingResult{}, types.NewUnparseableError("OCR not configured", err)
			}
			// The parse_started event was committed, which is the progress a
			// client sees until the converted parse starts.
			return types.ChunkingResult{NeedsConversion: needs.Reason}, nil
		}
		return types.ChunkingResult{}, err
	}
	figures := s.selectFiguresForParse(documentID, uploadID, result)
	split, diag := chunker.SplitParentChildWithDiagnostics(result.MarkdownContent, s.splitter)
	if len(split.Children) == 0 {
		// The splitter has no Chunks only when the Markdown is blank, which no
		// retry can change.
		return types.ChunkingResult{}, types.NewUnparseableError("the Source File has no extractable text", nil)
	}
	withParents := s.splitter.ParentChunkSize > 0
	set := chunkSet(documentID, split, withParents)
	if converted != nil {
		if err := s.applyLayout(ctx, documentID, uploadID, set.Chunks); err != nil {
			return types.ChunkingResult{}, err
		}
	}
	// Write the objects only once the split has Chunks: a parse that stores
	// nothing must not leave objects under the upload, where no reconcile
	// pass would find them. The Markdown is the text the splitter saw, with
	// the Figure links already rewritten, so the Chunk offsets index into
	// exactly these bytes.
	if err := s.storeFigures(ctx, figures); err != nil {
		return types.ChunkingResult{}, err
	}
	if err := s.files.PutObject(ctx, file.MarkdownKey(documentID, uploadID),
		[]byte(result.MarkdownContent), file.MarkdownContentType); err != nil {
		return types.ChunkingResult{}, fmt.Errorf("store parsed Markdown of document %s: %w", documentID, err)
	}

	err = s.store.ExecTx(ctx, func(ctx context.Context) error {
		if err := s.appendEvent(ctx, documentID, uploadID, types.IngestEventParseFinished,
			types.ParseFinishedDetail{Chunks: len(set.Chunks)}); err != nil {
			return err
		}
		if err := s.replaceFigures(ctx, documentID, uploadID, figures); err != nil {
			return err
		}
		if err := s.documents.SetParser(ctx, documentID, result.Parser); err != nil {
			return ingestDocumentError(err)
		}
		return s.chunks.ReplaceChunks(ctx, documentID, set)
	})
	if err != nil {
		return types.ChunkingResult{}, err
	}
	return chunkingResult(split, diag, withParents), nil
}

// parseSource turns one upload into Markdown: from the converter's stored
// text when converted names one, else by parsing the Source File. A
// *types.NeedsConversionError from the parser is returned unchanged so the
// caller can ask for the fallback.
func (s *ingestService) parseSource(ctx context.Context, doc *types.Document,
	converted *types.ConvertedSource,
) (*types.ParseResult, error) {
	if converted != nil {
		if converted.Converter == "" || converted.Key == "" {
			return nil, fmt.Errorf("document %s: converted Source File names no converter or key", doc.ID)
		}
		markdown, err := s.readObject(ctx, converted.Key, "converted Markdown", doc.ID)
		if err != nil {
			return nil, err
		}
		return &types.ParseResult{
			MarkdownContent: string(markdown),
			Parser:          converted.Converter,
		}, nil
	}

	fileContent, err := s.readObject(ctx, doc.ObjectKey, "Source File", doc.ID)
	if err != nil {
		return nil, err
	}
	result, err := s.parser.Parse(ctx, &types.ParseRequest{
		FileContent: fileContent,
		FileName:    doc.FileName,
		FileType:    doc.FileType,
		Title:       doc.Title,
	})
	if err != nil {
		var needs *types.NeedsConversionError
		if errors.As(err, &needs) {
			return nil, err
		}
		return nil, types.NewUnparseableError("the Source File could not be parsed", err)
	}
	if result.Parser == "" {
		return nil, fmt.Errorf("document %s: the parser named no parser", doc.ID)
	}
	return result, nil
}

// readObject reads one whole object under an upload. A missing object is an
// error: the caller's retry is what covers a transient store failure.
func (s *ingestService) readObject(ctx context.Context, key, what string, documentID uuid.UUID) ([]byte, error) {
	body, err := s.files.GetFile(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("open %s of document %s: %w", what, documentID, err)
	}
	data, readErr := io.ReadAll(body)
	closeErr := body.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read %s of document %s: %w", what, documentID, readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close %s of document %s: %w", what, documentID, closeErr)
	}
	return data, nil
}

// applyLayout sets each Chunk's Pages from the layout entries its
// [StartOffset, EndOffset) overlaps, sorted and distinct. An empty overlap
// leaves Pages nil, so a Chunk the layout does not cover is not reported as
// covering page 0 or an empty list.
func (s *ingestService) applyLayout(ctx context.Context, documentID, uploadID uuid.UUID,
	chunks []*types.Chunk,
) error {
	data, err := s.readObject(ctx, file.LayoutKey(documentID, uploadID), "layout", documentID)
	if err != nil {
		return err
	}
	var entries []types.LayoutEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("decode layout of document %s: %w", documentID, err)
	}
	for _, chunk := range chunks {
		pages := make([]int, 0)
		for _, entry := range entries {
			if entry.Page > 0 && entry.Start < chunk.EndOffset && entry.End > chunk.StartOffset {
				pages = append(pages, entry.Page)
			}
		}
		slices.Sort(pages)
		pages = slices.Compact(pages)
		if len(pages) > 0 {
			chunk.Pages = pages
		}
	}
	return nil
}

// ConvertSource reads one upload's Source File and converts it with the
// configured fallback converter, heartbeating through heartbeat on every
// poll while it works. It stores the converted Markdown and the layout map
// under the upload prefix, next to parsed.md, so delete, superseded-upload
// cleanup and the reconciler remove them with the prefix. A
// *types.UnparseableError means the converter rejected the file; any other
// error is retryable.
func (s *ingestService) ConvertSource(ctx context.Context, documentID, uploadID uuid.UUID,
	reason types.ConversionReason, heartbeat func(),
) (types.ConvertedSource, error) {
	if s.converter == nil {
		return types.ConvertedSource{}, fmt.Errorf("convert document %s: no Source converter configured", documentID)
	}
	doc, err := s.documents.GetDocumentByID(ctx, documentID)
	if err != nil {
		return types.ConvertedSource{}, ingestDocumentError(err)
	}
	if err := currentUploadError(doc.UploadID, uploadID); err != nil {
		return types.ConvertedSource{}, err
	}
	fileContent, err := s.readObject(ctx, doc.ObjectKey, "Source File", documentID)
	if err != nil {
		return types.ConvertedSource{}, err
	}
	result, err := s.converter.Convert(ctx, types.ConversionRequest{
		FileName: doc.FileName,
		Content:  fileContent,
		// A scan and an image both have no text layer to trust, so every page
		// is OCRed. After an anydoc error Docling decides for itself.
		ForceOCR: reason == types.ConversionReasonScanned || reason == types.ConversionReasonImage,
	}, heartbeat)
	if err != nil {
		return types.ConvertedSource{}, err
	}
	convertedKey := file.ConvertedMarkdownKey(documentID, uploadID)
	if err := s.files.PutObject(ctx, convertedKey, []byte(result.Markdown), file.MarkdownContentType); err != nil {
		return types.ConvertedSource{}, fmt.Errorf("store converted Markdown of document %s: %w", documentID, err)
	}
	if err := s.files.PutObject(ctx, file.LayoutKey(documentID, uploadID), result.Layout, file.LayoutContentType); err != nil {
		return types.ConvertedSource{}, fmt.Errorf("store layout of document %s: %w", documentID, err)
	}
	return types.ConvertedSource{Converter: s.converter.Name(), Key: convertedKey}, nil
}

// chunkingResult is the activity-facing report of a split: the stored counts,
// the tier whose output was used and every tier the chain tried or the
// validator rejected. The reasons mention sizes and offsets, never Document
// text.
func chunkingResult(split chunker.ParentChildResult, diag *chunker.Diagnostics, parents bool) types.ChunkingResult {
	result := types.ChunkingResult{
		Chunks:    len(split.Children),
		Tier:      string(diag.SelectedTier),
		TierChain: make([]string, len(diag.TierChain)),
		Rejected:  make([]types.ChunkingRejection, len(diag.Rejected)),
	}
	if parents {
		result.ParentChunks = len(split.Parents)
	}
	for i, tier := range diag.TierChain {
		result.TierChain[i] = string(tier)
	}
	for i, rejection := range diag.Rejected {
		result.Rejected[i] = types.ChunkingRejection{Tier: string(rejection.Tier), Reason: rejection.Reason}
	}
	return result
}

// selectFiguresForParse selects the Figures of one parse and rewrites their
// links in result.MarkdownContent. With Figures off it does nothing. The
// bytes are written later, once the Markdown is known to split into Chunks.
func (s *ingestService) selectFiguresForParse(documentID, uploadID uuid.UUID,
	result *types.ParseResult,
) []selectedFigure {
	if !s.figureSettings.Enabled {
		return nil
	}
	kept, rewritten := selectFigures(result.MarkdownContent, result.ImageRefs, figureSelection{
		DocumentID:     documentID,
		UploadID:       uploadID,
		FigureSettings: s.figureSettings,
	})
	result.MarkdownContent = rewritten
	return kept
}

// storeFigures writes each kept Figure's object. It runs before the
// transaction that commits the rows, so a failed attempt leaves objects the
// retry overwrites at the same deterministic keys.
func (s *ingestService) storeFigures(ctx context.Context, figures []selectedFigure) error {
	for _, figure := range figures {
		if err := s.files.PutObject(ctx, figure.Figure.ObjectKey, figure.Data, figure.Figure.MediaType); err != nil {
			return fmt.Errorf("store figure %d of document %s: %w",
				figure.Figure.Seq, figure.Figure.DocumentID, err)
		}
	}
	return nil
}

// replaceFigures replaces the Document's Figure rows in the caller's
// transaction, so a Figure row is committed only with the Chunks of the same
// parse. With Figures off it does nothing. A nil repository while Figures are
// on is a wiring bug, reported rather than silently storing nothing.
func (s *ingestService) replaceFigures(ctx context.Context, documentID, uploadID uuid.UUID, kept []selectedFigure) error {
	if !s.figureSettings.Enabled {
		return nil
	}
	if s.figures == nil {
		return fmt.Errorf("replace figures of document %s: no Figure repository", documentID)
	}
	figures := make([]*types.Figure, len(kept))
	for i, figure := range kept {
		figures[i] = figure.Figure
	}
	return s.figures.ReplaceFigures(ctx, documentID, uploadID, figures)
}

// chunkSet converts a parent-child split into the Chunk set to store. When
// the mode is off only the Chunks are stored, so a Document ingested without
// it has no Parent Chunk rows.
func chunkSet(documentID uuid.UUID, split chunker.ParentChildResult, parents bool) types.ChunkSet {
	set := types.ChunkSet{Chunks: make([]*types.Chunk, len(split.Children))}
	for i, child := range split.Children {
		set.Chunks[i] = &types.Chunk{
			DocumentID:    documentID,
			Seq:           child.Seq,
			Content:       child.Content,
			ContextHeader: child.ContextHeader,
			StartOffset:   child.Start,
			EndOffset:     child.End,
		}
	}
	if !parents {
		return set
	}
	set.Parents = make([]*types.ParentChunk, len(split.Parents))
	for i, parent := range split.Parents {
		set.Parents[i] = &types.ParentChunk{
			DocumentID:    documentID,
			Seq:           parent.Seq,
			Content:       parent.Content,
			ContextHeader: parent.ContextHeader,
			StartOffset:   parent.Start,
			EndOffset:     parent.End,
		}
	}
	set.ParentOf = make([]int, len(split.Children))
	for i, child := range split.Children {
		set.ParentOf[i] = child.Parent
	}
	return set
}

// EmbedBatch embeds the Chunks of one upload of a Document whose Seq is in
// [from, to) and that have no embedding yet, in one embedding call, then
// stores their vectors in one transaction with an embed_batch_finished Ingest
// Event. It returns how many Chunks it embedded; a range that is already
// embedded is a no-op and writes no event, because no batch finished embedding
// anything. The transaction commits only while uploadID is still the
// Document's current upload, so a superseded batch writes nothing.
// The text is the Chunk's ContextHeader, when it has one, followed by its
// Content, which is what a reader of that Chunk sees. A
// *types.EmbeddingUnconfiguredError means models.embedding is unset and cannot
// be fixed by retrying, and a *types.SupersededUploadError means a newer
// upload owns the Document and the batch is dropped. An embedding provider or
// database failure is retryable, so the activity retries this batch alone
// without re-parsing the Document.
func (s *ingestService) EmbedBatch(ctx context.Context, documentID, uploadID uuid.UUID, from, to int) (int, error) {
	if s.embedder == nil {
		return 0, &types.EmbeddingUnconfiguredError{}
	}
	// A stale batch must not spend a model call. The commit-time guard still
	// decides, because the upload can change during the call.
	if err := s.ensureCurrentUpload(ctx, documentID, uploadID); err != nil {
		return 0, err
	}
	chunks, err := s.chunks.ListUnembeddedChunks(ctx, documentID, from, to)
	if err != nil {
		return 0, err
	}
	if len(chunks) == 0 {
		// The range is already embedded, or the Document's Chunks changed
		// under it. Either way there is nothing to do here.
		return 0, nil
	}

	texts := make([]string, len(chunks))
	for i, c := range chunks {
		texts[i] = chunkText(c)
	}
	vectors, err := s.embedder.Embed(ctx, texts)
	if err != nil {
		return 0, fmt.Errorf("embed %d Chunks %d-%d of document %s: %w",
			len(chunks), from, to, documentID, err)
	}
	if len(vectors) != len(chunks) {
		return 0, fmt.Errorf("embedding model returned %d vectors for %d Chunks %d-%d of document %s",
			len(vectors), len(chunks), from, to, documentID)
	}

	model := s.embedder.GetModelName()
	err = s.store.ExecTx(ctx, func(ctx context.Context) error {
		if err := s.appendEvent(ctx, documentID, uploadID, types.IngestEventEmbedBatchFinished,
			types.EmbedBatchFinishedDetail{From: from, To: to, Chunks: len(chunks)}); err != nil {
			return err
		}
		for i, c := range chunks {
			if err := s.chunks.SetChunkEmbedding(ctx, c.ID, vectors[i], model); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(chunks), nil
}

// Complete marks one upload of a Document completed once every Chunk has an
// embedding, in one transaction that records the completed Ingest Event,
// counts the Chunks without one and sets the status. The transaction commits
// only while uploadID is still the current upload, so a superseded run never
// completes the new upload. A missing embedding is a retryable error naming
// the count, so the Document is never completed with part of its Chunks
// unembedded and the completed event rolls back with it. A
// *types.DocumentNotFoundError means the Document row is gone and a
// *types.SupersededUploadError means a newer upload owns it; neither can be
// fixed by retrying.
func (s *ingestService) Complete(ctx context.Context, documentID, uploadID uuid.UUID) error {
	err := s.store.ExecTx(ctx, func(ctx context.Context) error {
		if err := s.appendEvent(ctx, documentID, uploadID, types.IngestEventCompleted, struct{}{}); err != nil {
			return err
		}
		missing, err := s.chunks.CountChunksWithoutEmbedding(ctx, documentID)
		if err != nil {
			return err
		}
		if missing > 0 {
			return fmt.Errorf("document %s: %d Chunks without an embedding", documentID, missing)
		}
		if err := s.documents.SetParseStatus(ctx, documentID, types.ParseStatusCompleted, ""); err != nil {
			return ingestDocumentError(err)
		}
		return nil
	})
	return ingestDocumentError(err)
}

// chunkText is the text a Chunk is embedded from: its ContextHeader, such as
// a heading breadcrumb, above its source text when there is one. The source
// text is trimmed exactly as chunker.Chunk.EmbeddingContent trims it, so the
// token count the chunker checked is the count this process embeds. The BM25
// index (migrations/00008_bm25_chunks.sql) and SearchBM25Chunks
// (internal/db/queries/chunks.sql) index the stored context_header and
// content columns instead: untrimmed, ContextHeader || E'\n\n' || Content.
// That differs from this text only in surrounding whitespace, which the word
// tokenizer ignores, so the indexed words are the same; the index and the
// query must still match each other exactly.
func chunkText(c *types.Chunk) string {
	body := strings.TrimSpace(c.Content)
	if c.ContextHeader == "" {
		return body
	}
	return c.ContextHeader + "\n\n" + body
}

// MarkFailed records that one upload of a Document failed, with a reason
// short enough to show beside the Document, in one transaction that also
// records the failed Ingest Event. It commits only while uploadID is still
// the current upload, so a superseded run never marks the new upload failed.
// A Document deleted since the failure has no row left to mark, so that is
// not an error and writes no event.
func (s *ingestService) MarkFailed(ctx context.Context, documentID, uploadID uuid.UUID, reason string) error {
	err := s.store.ExecTx(ctx, func(ctx context.Context) error {
		if err := s.appendEvent(ctx, documentID, uploadID, types.IngestEventFailed,
			types.FailedDetail{Reason: reason}); err != nil {
			return err
		}
		if err := s.documents.SetParseStatus(ctx, documentID, types.ParseStatusFailed, reason); err != nil {
			return ingestDocumentError(err)
		}
		return nil
	})
	var missing *types.DocumentNotFoundError
	if errors.As(err, &missing) {
		return nil
	}
	return err
}

// DeleteSupersededUploads removes the objects of a Document's uploads that
// were replaced before uploadID, after uploadID's Chunks are committed. It
// first checks, under the Document row lock, that uploadID is still the
// Document's current upload; a newer upload means this run is superseded and
// nothing is deleted.
//
// An upload is replaced only if its newest object is older than uploadID's
// oldest object. A prefix with a newer object is a later re-upload, possibly
// still in flight, and is left for the reconciler. If uploadID has no objects
// at all, nothing is safe to delete and the mismatch is logged.
//
// It is idempotent, so a retry or a second run deletes nothing twice. A
// missing Document is a *types.DocumentNotFoundError.
func (s *ingestService) DeleteSupersededUploads(ctx context.Context, documentID, uploadID uuid.UUID) error {
	err := s.store.ExecTx(ctx, func(ctx context.Context) error {
		current, err := s.documents.LockDocumentUploadID(ctx, documentID)
		if err != nil {
			return ingestDocumentError(err)
		}
		return currentUploadError(current, uploadID)
	})
	if err != nil {
		return err
	}

	objects, err := s.files.ListObjects(ctx, file.DocumentPrefix(documentID))
	if err != nil {
		return fmt.Errorf("list objects of document %s: %w", documentID, err)
	}
	var (
		currentOldest time.Time
		currentCount  int
		newest        = make(map[uuid.UUID]time.Time)
	)
	for _, object := range objects {
		objectDocument, objectUpload, err := file.ParseKey(object.Key)
		if err != nil || objectDocument != documentID {
			// A key outside this Document and upload layout is left to the
			// reconciler, which reports it; deleting this Document's replaced
			// uploads does not depend on it.
			continue
		}
		if objectUpload == uploadID {
			if currentCount == 0 || object.LastModified.Before(currentOldest) {
				currentOldest = object.LastModified
			}
			currentCount++
			continue
		}
		if newestTime, ok := newest[objectUpload]; !ok || object.LastModified.After(newestTime) {
			newest[objectUpload] = object.LastModified
		}
	}
	if currentCount == 0 {
		logger.Ctx(ctx).Warn("ingest: current upload has no objects; leaving replaced uploads",
			zap.Stringer("document", documentID), zap.Stringer("upload", uploadID))
		return nil
	}
	deleted := 0
	for staleUpload, newestObject := range newest {
		if !newestObject.Before(currentOldest) {
			continue
		}
		if err := s.files.DeletePrefix(ctx, file.UploadPrefix(documentID, staleUpload)); err != nil {
			return fmt.Errorf("delete upload %s of document %s: %w", staleUpload, documentID, err)
		}
		deleted++
	}
	if deleted > 0 {
		logger.Ctx(ctx).Info("ingest: superseded uploads deleted",
			zap.Stringer("document", documentID), zap.Int("uploads", deleted))
	}
	return nil
}

// ingestDocumentError maps the repository's missing-Document error to the
// domain error the activities treat as non-retryable. Other errors pass
// through, nil included.
func ingestDocumentError(err error) error {
	if errors.Is(err, repository.ErrDocumentNotFound) {
		return &types.DocumentNotFoundError{}
	}
	return err
}

// appendEvent records one Ingest Event for uploadID in ctx, then checks, in
// the same transaction, that the Document still points at that upload. A
// caller inside an ExecTx gets the event committed or rolled back with the
// data it describes, so a step that claims to have finished never leaves an
// event when its data does not land. It is the first statement of every such
// transaction: the insert locks the Document row before the transaction
// touches any Chunk rows, the same order the delete cascade uses, so the two
// cannot deadlock. The lock is held until commit, which is what orders seq by
// commit and makes the upload check race-free: no re-upload can commit
// between the insert and the check. A different upload means a newer upload
// owns the Document, so the transaction rolls back with a
// *types.SupersededUploadError.
func (s *ingestService) appendEvent(ctx context.Context, documentID, uploadID uuid.UUID, eventType string, detail any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("encode %s event of document %s: %w", eventType, documentID, err)
	}
	_, err = s.events.InsertIngestEvent(ctx, &types.IngestEvent{
		DocumentID: documentID,
		UploadID:   uploadID,
		Type:       eventType,
		Detail:     raw,
	})
	if err != nil {
		return ingestDocumentError(err)
	}
	return s.ensureCurrentUpload(ctx, documentID, uploadID)
}

// ensureCurrentUpload returns a *types.SupersededUploadError unless uploadID
// is the Document's current upload. The caller either holds the Document row
// lock already (appendEvent's insert took it) or is only avoiding wasted work
// (the pre-parse and pre-embed checks); the commit-time guard is what makes a
// stale activity safe.
func (s *ingestService) ensureCurrentUpload(ctx context.Context, documentID, uploadID uuid.UUID) error {
	current, err := s.documents.GetDocumentUploadID(ctx, documentID)
	if err != nil {
		return ingestDocumentError(err)
	}
	return currentUploadError(current, uploadID)
}

// currentUploadError returns a *types.SupersededUploadError unless current is
// uploadID.
func currentUploadError(current, uploadID uuid.UUID) error {
	if current != uploadID {
		return &types.SupersededUploadError{}
	}
	return nil
}
