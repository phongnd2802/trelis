// Command server builds the trelis binary (bin/trelis from make build,
// /trelis in the image; `go run ./cmd/server` in development), which runs the
// Trelis HTTP service.
//
//	trelis -config config/trelis.yaml
//	trelis -config config/trelis.yaml admin <command>
//
// The admin commands create Principals, Groups, memberships and API keys
// (run `trelis admin` for the list); they migrate Postgres and exit without
// serving. Every HTTP route except /healthz and /readyz needs an API key.
//
// On start it applies pending Postgres migrations, then serves. The ingest
// workflow's worker runs in the process, retrying in the background while
// Temporal is unreachable, as the bucket is created while object storage is.
// GET /readyz probes Postgres, object storage, Neo4j and Temporal; the last
// three are reached lazily, so the service starts even while they are still
// coming up.
// SIGINT or SIGTERM stops accepting connections, drains in-flight requests
// for up to server.shutdown_timeout and stops the worker before exiting.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/neo4j/neo4j-go-driver/v6/neo4j"
	"go.opentelemetry.io/otel"
	"go.temporal.io/sdk/client"
	teltrace "go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/phongnd2802/trelis/internal/agent"
	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/application/service"
	"github.com/phongnd2802/trelis/internal/application/service/file"
	"github.com/phongnd2802/trelis/internal/buildinfo"
	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/db"
	"github.com/phongnd2802/trelis/internal/handler"
	"github.com/phongnd2802/trelis/internal/ingest"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/mcpclient"
	"github.com/phongnd2802/trelis/internal/models/chat"
	"github.com/phongnd2802/trelis/internal/models/embedding"
	"github.com/phongnd2802/trelis/internal/models/rerank"
	"github.com/phongnd2802/trelis/internal/parser"
	"github.com/phongnd2802/trelis/internal/parser/docling"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/router"
	"github.com/phongnd2802/trelis/internal/secrets"
	"github.com/phongnd2802/trelis/internal/tokenizer"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// bucketRetry is how long ensureBucket waits between attempts.
const bucketRetry = 2 * time.Second

// ensureBucket creates the bucket if it is missing. The first attempt runs
// before serving, so a reachable store has its bucket before any upload;
// if it fails, Trelis serves anyway (storage shows down in /readyz, as a
// Neo4j or Temporal still coming up does) and keeps trying until ctx ends.
func ensureBucket(ctx context.Context, files *file.S3FileService) {
	err := files.EnsureBucket(ctx)
	if err == nil {
		return
	}
	logger.Ctx(ctx).Warn("storage: bucket not ready, retrying in the background", zap.Error(err))
	go func() {
		t := time.NewTicker(bucketRetry)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if err := files.EnsureBucket(ctx); err != nil {
				logger.Ctx(ctx).Debug("storage: bucket still not ready", zap.Error(err))
				continue
			}
			logger.Ctx(ctx).Info("storage: bucket ready")
			return
		}
	}()
}

// workerRetry is how long startWorker waits between attempts while Temporal
// is unreachable.
const workerRetry = 2 * time.Second

// startWorker runs one Temporal worker in the background, retrying while
// Temporal is unreachable, the way ensureBucket waits for object storage: the
// service starts and serves either way, and /readyz reports Temporal. name
// says which worker a record is about. The returned stop function cancels the
// retries, stops a running worker and waits for it, so shutdown finishes
// before its Temporal client closes.
func startWorker(ctx context.Context, name, taskQueue string, newWorker func() worker.Worker) (stop func()) {
	workerCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		first := true
		for {
			w := newWorker()
			err := w.Start()
			if err == nil {
				logger.Ctx(ctx).Info("temporal worker started",
					zap.String("worker", name), zap.String("task_queue", taskQueue))
				<-workerCtx.Done()
				w.Stop()
				return
			}
			// One warning when Temporal is first found down, then debug: a
			// long outage should not fill the log with the same line.
			if first {
				logger.Ctx(ctx).Warn("temporal worker not ready, retrying in the background",
					zap.String("worker", name), zap.Error(err))
				first = false
			} else {
				logger.Ctx(ctx).Debug("temporal worker still not ready",
					zap.String("worker", name), zap.Error(err))
			}
			select {
			case <-workerCtx.Done():
				return
			case <-time.After(workerRetry):
			}
		}
	}()
	return func() {
		cancel()
		<-stopped
	}
}

// startReconciler runs one Reconcile pass in the background, then one every
// interval, until ctx ends. Every replica runs it; every step is idempotent,
// so two replicas cannot start a workflow twice or delete a live prefix
// (ADR-0005, ADR-0006). A failed pass logs at warn and the next tick tries
// again. The returned stop function cancels the loop and waits for a pass in
// flight, so shutdown finishes before its Temporal client closes.
func startReconciler(ctx context.Context, svc interfaces.ReconcileService, interval time.Duration) (stop func()) {
	loopCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			// A pass cut short by shutdown is not a failure.
			if err := svc.Reconcile(loopCtx); err != nil && loopCtx.Err() == nil {
				logger.Ctx(ctx).Warn("reconciler pass failed", zap.Error(err))
			}
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() {
		cancel()
		<-stopped
	}
}

// readyTimeout bounds each dependency probe behind /readyz.
const readyTimeout = 2 * time.Second

func main() {
	configPath := flag.String("config", "config/trelis.yaml", "path to the YAML config file")
	flag.Parse()

	if err := run(*configPath, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "trelis:", err)
		os.Exit(1)
	}
}

// logOutput is where the logger's stdout core writes. An admin command logs to
// stderr so the command's result on stdout stays machine-readable; the server
// logs to stdout.
func logOutput(admin bool) io.Writer {
	if admin {
		return os.Stderr
	}
	return os.Stdout
}

// logExit records a failed server run once, before main prints it to stderr.
// Admin errors are operator mistakes that main already prints, so they are not
// logged here. The stacktrace is suppressed because at this point it would
// only show this defer, not the failure.
func logExit(ctx context.Context, admin bool, err error) {
	if admin || err == nil {
		return
	}
	logger.Ctx(ctx).
		WithOptions(zap.AddStacktrace(zapcore.FatalLevel)).
		Error("trelis exited with an error", zap.Error(err))
}

func run(configPath string, args []string) (err error) {
	if len(args) > 0 && args[0] != "admin" {
		return fmt.Errorf("unknown command %q (want none, or admin)", args[0])
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	l, closeLog, err := logger.NewWithWriter(cfg.Log, logOutput(len(args) > 0))
	if err != nil {
		return err
	}
	zap.ReplaceGlobals(l)
	defer func() { _ = closeLog() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Log the returned error once it can reach the file as well as main's
	// stderr. Registered after closeLog so it runs before the file closes.
	defer func() { logExit(ctx, len(args) > 0, err) }()
	// After the first signal, restore default handling so a second one
	// force-quits instead of waiting out the drain.
	go func() { <-ctx.Done(); stop() }()

	// The prompts are validated before anything sends one: an invalid set must
	// stop the service rather than reach a model with a missing variable.
	registry, err := prompts.Load()
	if err != nil {
		return err
	}
	// CI's compose smoke test greps this record for the exact revision
	// scripts/revision.sh printed; keep the message and the field name.
	logger.Ctx(ctx).Info("trelis build", zap.String("revision", buildinfo.Revision))
	logger.Ctx(ctx).Info("prompts loaded", zap.String("prompt_set_version", registry.SetVersion()))

	pool, err := db.Open(ctx, cfg.Postgres.DSN())
	if err != nil {
		return err
	}
	defer pool.Close()
	applied, err := db.Migrate(ctx, pool)
	if err != nil {
		return err
	}
	// CI's compose smoke test greps this record for "applied":0.
	logger.Ctx(ctx).Info("postgres migrated", zap.Int("applied", applied))
	dbStore := db.NewStore(pool)
	principalRepo, keyRepo := repository.NewPrincipalRepository(dbStore), repository.NewAPIKeyRepository(dbStore)
	principals := service.NewPrincipalService(dbStore, principalRepo, keyRepo)

	if len(args) > 0 {
		return admin(ctx, principals, args[1:], os.Stdout)
	}

	// Tracing is installed before the Temporal client and workers: both read
	// the global provider and propagator when they are built. A disabled
	// configuration installs a no-op provider and opens no connection. The
	// deferred flush runs after the workers stop, so spans from activities
	// that finished during shutdown are still exported.
	shutdownTracing, err := tracing.Setup(ctx, cfg.Tracing, cfg.Env)
	if err != nil {
		return err
	}
	defer func() {
		flushCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
		defer cancel()
		if err := shutdownTracing(flushCtx); err != nil {
			// The exporter's error can carry a response body; the warning
			// names the failure and nothing else.
			logger.Ctx(ctx).Warn("tracing: flush failed")
		}
	}()
	temporalTracing, err := teltrace.NewTracingInterceptor(teltrace.TracerOptions{
		TextMapPropagator: otel.GetTextMapPropagator(),
	})
	if err != nil {
		return fmt.Errorf("temporal tracing interceptor: %w", err)
	}

	graph, err := neo4j.NewDriver(cfg.Neo4j.URI(), neo4j.BasicAuth(cfg.Neo4j.User, cfg.Neo4j.Password, ""))
	if err != nil {
		return fmt.Errorf("neo4j: %w", err)
	}
	defer func() { _ = graph.Close(context.Background()) }()

	temporal, err := client.NewLazyClient(client.Options{
		HostPort:  cfg.Temporal.HostPort(),
		Namespace: cfg.Temporal.Namespace,
		Logger:    logger.NewTemporal(l),
		// The SDK applies a client interceptor that also implements
		// WorkerInterceptor to every worker built from this client. Adding it
		// to worker options too would record every workflow and activity span
		// twice.
		Interceptors: []interceptor.ClientInterceptor{temporalTracing},
	})
	if err != nil {
		return fmt.Errorf("temporal: %w", err)
	}
	defer temporal.Close()

	s3 := cfg.Storage.S3
	files, err := file.NewS3FileService(file.S3Options{
		Endpoint:        s3.Endpoint,
		Region:          s3.Region,
		Bucket:          s3.Bucket,
		AccessKeyID:     s3.AccessKeyID,
		SecretAccessKey: s3.SecretAccessKey,
		ForcePathStyle:  s3.ForcePathStyle,
	})
	if err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	if s3.CreateBucket {
		ensureBucket(ctx, files)
	}
	docRepo := repository.NewDocumentRepository(dbStore)
	eventRepo := repository.NewIngestEventRepository(dbStore)
	conversationRepo := repository.NewConversationRepository(dbStore)
	toolApprovalService := service.NewToolApprovalService(dbStore,
		repository.NewToolApprovalRepository(dbStore), cfg.MCP.ApprovalTimeout)
	// The embedder is optional: without a configured embedding role, ingest
	// still parses and chunks, and the embed step fails the Document with a
	// reason an operator can act on.
	var embedder embedding.Embedder
	if cfg.Models.Embedding.Configured() {
		embedder, err = embedding.New(cfg.Models.Embedding)
		if err != nil {
			return fmt.Errorf("embedding model: %w", err)
		}
	} else {
		logger.Ctx(ctx).Warn("no embedding model configured; Documents will fail ingest until one is set")
	}
	// The reranker is optional too: without a configured rerank role, a
	// request that names rerank answers service unavailable instead of
	// silently skipping the stage.
	var reranker rerank.Reranker
	if cfg.Models.Rerank.Configured() {
		reranker, err = rerank.New(cfg.Models.Rerank)
		if err != nil {
			return fmt.Errorf("rerank model: %w", err)
		}
	}
	// The chat role is optional as well: without it /answer answers service
	// unavailable instead of inventing an answer.
	var (
		answerGenerator interfaces.Generator
		chatRole        interfaces.ToolCaller
	)
	if cfg.Models.Chat.Configured() {
		chatClient, err := chat.NewChat("models.chat", cfg.Models.Chat)
		if err != nil {
			return fmt.Errorf("chat model: %w", err)
		}
		role := chat.Generator(chatClient)
		answerGenerator, chatRole = role, role
	} else {
		logger.Ctx(ctx).Warn("no chat model configured; pipeline and agent answers will answer service unavailable")
	}
	starter := ingest.NewStarter(temporal, cfg.Temporal.TaskQueue)
	chunkRepo := repository.NewChunkRepository(dbStore)
	figureRepo := repository.NewFigureRepository(dbStore)
	// One Starter serves both roles: the ingest start and the delete cleanup.
	documentService := service.NewDocumentService(dbStore, docRepo, principalRepo, eventRepo,
		chunkRepo, figureRepo, files, starter, starter,
		service.WithImageUploads(cfg.Parsing.Docling.Enabled()))
	// Docling is the fallback converter for a Source File anydoc cannot read
	// or one that is a scan (ADR-0019). An empty base URL disables it, so
	// such a file fails with "OCR not configured" instead of waiting for a
	// service that is not configured. A slow Docling start never blocks
	// Trelis: only the conversion activity talks to it.
	ingestOptions := []service.IngestOption{
		service.WithFigures(figureRepo, service.FigureSettings{
			Enabled:        cfg.Figures.Enabled,
			MinSidePx:      cfg.Figures.MinSidePx,
			MinBytes:       cfg.Figures.MinBytes,
			MaxPerDocument: cfg.Figures.MaxPerDocument,
		}),
	}
	if cfg.Parsing.Docling.Enabled() {
		doclingClient, err := docling.NewClient(docling.Config{
			BaseURL:      cfg.Parsing.Docling.BaseURL,
			OCREngine:    cfg.Parsing.Docling.OCREngine,
			OCRLang:      cfg.Parsing.Docling.Languages(),
			PollInterval: cfg.Parsing.Docling.PollInterval,
		})
		if err != nil {
			return fmt.Errorf("parsing.docling: %w", err)
		}
		ingestOptions = append(ingestOptions,
			service.WithSourceConverter(docling.NewConverter(doclingClient)))
	} else {
		logger.Ctx(ctx).Warn("no Docling base URL configured; scanned Source Files will fail ingest")
	}
	// Chunk sizes are counted in the embedding model's own tokens, whether or
	// not ingest can embed a Document. A lite build has only the estimate, so
	// say once at startup which unit this process uses.
	chunkTokenizer, tokenizerInfo, err := tokenizer.Load(cfg.Models.Embedding.Tokenizer)
	if err != nil {
		return err
	}
	if tokenizerInfo.Name == tokenizer.EstimateName {
		logger.Ctx(ctx).Warn("chunk sizes are estimated; build with -tags hftokenizers after `make tokenizer` to count the embedding model's tokens")
	}
	splitterConfig := cfg.Chunking.SplitterConfig()
	splitterConfig.Tokenizer = chunkTokenizer
	ingestActivities := ingest.NewActivities(service.NewIngestService(dbStore, docRepo,
		chunkRepo, eventRepo, files, parser.NewFormatRouter(cfg.Figures.Enabled, cfg.Parsing.Docling.MinCharsPerPage), embedder,
		splitterConfig, ingestOptions...), documentService)
	// A conversion heartbeats on every poll, so a missed poll is a signal
	// only if it lasts several intervals; one minute remains the floor.
	doclingHeartbeatTimeout := max(time.Minute, 5*cfg.Parsing.Docling.PollInterval)
	stopIngestWorker := startWorker(ctx, "ingest", cfg.Temporal.TaskQueue, func() worker.Worker {
		return ingest.NewWorker(temporal, cfg.Temporal.TaskQueue, cfg.Temporal.ModelTaskQueue,
			cfg.Models.Embedding.BatchSize, cfg.Parsing.Docling.Timeout, doclingHeartbeatTimeout,
			ingestActivities)
	})
	defer stopIngestWorker()
	stopModelWorker := startWorker(ctx, "models", cfg.Temporal.ModelTaskQueue, func() worker.Worker {
		return ingest.NewModelWorker(temporal, cfg.Temporal.ModelTaskQueue,
			cfg.Temporal.ModelActivitiesPerSecond, ingestActivities)
	})
	defer stopModelWorker()
	stopReconciler := startReconciler(ctx,
		service.NewReconcileService(docRepo, files, starter), cfg.Reconciler.Interval)
	defer stopReconciler()
	docs := handler.NewDocumentHandler(documentService, cfg.Storage.MaxFileSize())
	retrievalService := service.NewRetrievalService(docRepo, repository.NewChunkSearcher(dbStore), embedder, reranker, answerGenerator,
		service.WithHistoryBudget(cfg.Conversation.HistoryBudget))
	chunkReader := repository.NewChunkReader(dbStore)
	// The MCP manager owns every server's session, YAML and stored, so a saved
	// change applies to the next answer without a restart (ADR-0012).
	mcpServerRepo := repository.NewMCPServerRepository(dbStore)
	// Without a key, secret storage is unconfigured: a header or oauth server
	// is refused at save and a stored one is not dialled (ADR-0013).
	secretBox, err := secrets.New(cfg.SecretKey)
	if err != nil {
		return fmt.Errorf("secret key: %w", err)
	}
	if secretBox == nil {
		logger.Ctx(ctx).Warn("no secret key configured; MCP servers that need a secret cannot be saved or used")
	}
	mcpManager := mcpclient.NewManager()
	defer mcpManager.Close()
	mcpServerService := service.NewMCPServerService(mcpServerRepo, mcpManager, cfg.MCP.Servers,
		service.WithMCPServerSecrets(secretBox),
		service.WithMCPServerPublicURL(cfg.Server.PublicURL),
		service.WithMCPServerTransactions(dbStore))
	for _, server := range cfg.MCP.Servers {
		mcpManager.Apply(ctx, server)
	}
	if err := mcpServerService.LoadStoredMCPServers(ctx); err != nil {
		return err
	}
	// The Agent Answer registry is built from the same retrieval service and
	// Chunk reader the routes use, plus the External Tools of every connected
	// MCP server. Each answer snapshots them when it begins.
	var agentEngine interfaces.AgentEngine
	if chatRole != nil {
		registry := agent.NewRegistry(
			agent.NewChunkSearchTool(retrievalService),
			agent.NewDocumentReadTool(chunkReader),
		)
		agentEngine = agent.NewEngine(registry, chatRole, cfg.Agent.MaxSteps,
			agent.WithExternalTools(mcpManager),
			agent.WithRestrictedDocumentChecker(docRepo))
	}
	retrieval := handler.NewRetrievalHandler(retrievalService)
	answerService := service.NewAnswerService(retrievalService, answerGenerator, conversationRepo, docRepo,
		service.WithHistoryMaxTurns(cfg.Conversation.HistoryMaxTurns),
		service.WithAgentEngine(agentEngine),
		service.WithToolApprovals(toolApprovalService),
		service.WithHistoryCompactor(retrievalService))
	answers := handler.NewAnswerHandler(answerService)
	conversations := handler.NewConversationHandler(service.NewConversationService(conversationRepo, docRepo))
	chunks := handler.NewChunkHandler(service.NewChunkService(chunkReader))
	toolApprovals := handler.NewToolApprovalHandler(toolApprovalService)
	mcpServers := handler.NewMCPServerHandler(mcpServerService)
	version := handler.NewVersionHandler(buildinfo.Describe(cfg.Models, registry, cfg.Chunking, tokenizerInfo))

	ready := router.Readiness{Timeout: readyTimeout, Checks: []router.Check{
		{Name: "postgres", Probe: pool.Ping},
		{Name: "storage", Probe: files.CheckConnectivity},
		{Name: "neo4j", Probe: graph.VerifyConnectivity},
		{Name: "temporal", Probe: func(ctx context.Context) error {
			_, err := temporal.CheckHealth(ctx, &client.CheckHealthRequest{})
			return err
		}},
	}}

	ln, err := net.Listen("tcp", cfg.Server.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Server.Addr, err)
	}
	// The integration harness reads addr from this record (listeningAddr);
	// keep the message and the field name.
	logger.Ctx(ctx).Info("trelis listening", zap.String("addr", ln.Addr().String()), zap.String("config", configPath))

	serveErr := router.Serve(ctx, ln, router.New(ready, service.NewAuthService(principalRepo, keyRepo),
		handler.NewPrincipalHandler(principals), version, docs, retrieval, answers, conversations, chunks,
		toolApprovals, mcpServers, cfg.Server.Swagger), cfg.Server.ShutdownTimeout)
	closeCtx, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), cfg.Server.ShutdownTimeout)
	defer cancelClose()
	if err := answerService.Close(closeCtx); err != nil {
		logger.Ctx(ctx).Warn("answer generation still running at shutdown", zap.Error(err))
	}
	if serveErr != nil {
		return serveErr
	}
	logger.Ctx(ctx).Info("trelis stopped")
	return nil
}
