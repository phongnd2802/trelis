# Trelis

[English](README.md) · **Tiếng Việt**

Trelis là một dịch vụ RAG có phân quyền: hệ thống trả lời câu hỏi trên một kho
tài liệu kèm nguồn trích dẫn, không bao giờ để người đọc thấy tài liệu họ không
có quyền đọc, và chỉ ra **bằng số liệu** kỹ thuật truy xuất nào thực sự có ích.

Mỗi kỹ thuật trong Trelis đều được đo trên một benchmark multi-hop công khai
([MultiHop-RAG](https://github.com/yixuantt/MultiHop-RAG)) bằng một eval
harness độc lập trước khi được giữ lại.

![Màn hình Ask: câu hỏi multi-hop được trả lời kèm trích dẫn](docs/images/ask-pipeline.png)

## Điểm nổi bật

- **Truy xuất hybrid, có số liệu chứng minh.** Dense (pgvector), BM25
  (pg_search), Reciprocal Rank Fusion, rerank, mở rộng parent-child, viết lại
  câu hỏi (query rewrite), tách câu hỏi (query decomposition) và HyDE. Mỗi kỹ
  thuật là một công tắc trong Retrieval Config và có một dòng riêng trong
  Ablation Matrix.
- **Hai cách trả lời.** *Pipeline Answer* (truy xuất một lần rồi viết câu trả
  lời kèm trích dẫn) và *Agent Answer* (vòng lặp gọi tool `chunk_search` và
  `document_read`, tự lên kế hoạch tìm kiếm). Cả hai đều stream qua SSE.
- **Phân quyền xuyên suốt.** Mỗi Document có một Access List (Principal, Group
  hoặc mọi người). Truy xuất, trích dẫn, xem trước, hình ảnh và tool của agent
  đều lọc theo đó, và eval harness đo **Leakage rate** trên một bộ truy cập đối
  kháng: hiện là **0 trên 30** lần thử.
- **MCP client có Tool Approval.** Agent có thể gọi External Tool trên các MCP
  server (header tĩnh hoặc OAuth), có allow-list, xử lý kết quả không tin cậy,
  người dùng duyệt từng lần gọi, và chặn tool gửi ra ngoài sau khi đã đọc một
  tài liệu hạn chế.
- **Ingest bền vững trên Temporal.** Upload PDF, DOCX, XLSX, PPTX, Markdown,
  CSV hoặc ảnh. Parse (anydoc chạy trong process, Docling OCR làm phương án dự
  phòng cho file scan), chunker hiểu cấu trúc tài liệu với kích thước tính theo
  token của chính model embedding (có nhận diện văn bản pháp luật tiếng Việt),
  embedding theo lô, và tiến độ trực tiếp qua SSE. Một reconciler tự sửa những
  gì còn dang dở.
- **Trích dẫn kiểm chứng được.** Bấm vào trích dẫn là đoạn (Chunk) được trích
  dẫn sẽ được tô sáng trong file gốc: trên đúng trang PDF (theo layout của
  Docling hoặc khớp text layer) hoặc trong văn bản đã parse.
- **Quan sát hệ thống (observability).** Trace OpenTelemetry gửi tới Langfuse
  kèm prompt, completion, input/output của tool, Prompt Version và model thực
  sự đã trả lời. Prompt được lưu dưới dạng YAML có version theo hash nội dung,
  và `GET /version` cho biết revision, bộ prompt và các model.

## Kết quả

Mọi số liệu đến từ eval harness (`eval/`), báo cáo đầy đủ có khoảng tin cậy
95% bằng bootstrap. Các dòng truy xuất dùng Golden Set MultiHop-RAG 500 câu
phân tầng (441 câu được chấm) trên toàn bộ 609 tài liệu của corpus, embedding
`qwen3-embedding-8b` và rerank `cohere/rerank-5-fast`.

**Truy xuất** (Chunk 512 rune):

| Retrieval Config | Recall@5 | Recall@10 | MRR | nDCG@10 |
|---|---|---|---|---|
| BM25 | 0.621 | 0.744 | 0.780 | 0.659 |
| Dense | 0.630 | 0.779 | 0.797 | 0.678 |
| BM25 + dense (RRF) | 0.666 | 0.811 | 0.828 | 0.714 |
| **BM25 + dense + rerank** | **0.736** | **0.840** | **0.895** | **0.774** |

**Kích thước Chunk tính theo token của model embedding** (BM25 + dense + rerank):

| Kích thước Chunk | Recall@5 | Recall@10 | MRR | nDCG@10 |
|---|---|---|---|---|
| 128 token | 0.729 | 0.838 | 0.898 | 0.771 |
| 256 token | 0.747 | 0.856 | 0.892 | 0.779 |

**Pipeline Answer và Agent Answer** (100 câu, BM25 + dense):

| Chỉ số | Pipeline Answer | Agent Answer |
|---|---|---|
| Correctness (đúng) | 0.690 | **0.859** |
| Faithfulness (bám nguồn) | 0.911 | 0.917 |
| Citation precision (trích dẫn chính xác) | 0.938 | 0.942 |
| Recall bằng chứng | 0.817 | 0.966 |
| Chi phí cho mỗi câu trả lời đúng | **$0.0024** | $0.0276 |

Agent trả lời đúng nhiều hơn vì tìm được nhiều bằng chứng hơn (tỉ lệ truy xuất
trượt giảm từ 11% xuống 1%), nhưng chi phí cho mỗi câu trả lời đúng cao gấp
khoảng 11 lần. Chi tiết, phương pháp và mọi file kết quả nằm ở
[eval/baselines/README.md](eval/baselines/README.md).

## Hình ảnh

**Agent Answer:** dòng thời gian hiển thị từng bước, từng lần gọi tool, tham số
và các nguồn tìm được.

![Agent Answer với dòng thời gian gọi tool](docs/images/ask-agent.png)

**Trích dẫn kiểm chứng được:** bấm vào trích dẫn để mở nguồn, đoạn được trích
dẫn được tô sáng (ở đây là một file DOCX tiếng Việt).

![Đoạn được trích dẫn tô sáng trong tài liệu gốc](docs/images/citation-highlight.png)

**Documents:** upload kèm Access List, theo dõi ingest trực tiếp, xem bản gốc
hoặc Markdown đã parse.

![Trang Documents](docs/images/documents.png)

## Kiến trúc

```mermaid
flowchart LR
    Web["Web app<br/>React · Vite · shadcn/ui"] -->|HTTP + SSE| API
    Eval["Eval harness<br/>Python · record/replay proxy"] -->|chỉ qua HTTP API công khai| API
    subgraph Trelis["Trelis (một process Go)"]
        API["HTTP API<br/>chi · xác thực · Access List"] --> Svc["Services<br/>retrieve · answer · agent · MCP client"]
        Workers["Temporal workers<br/>ingest · gọi model có giới hạn tốc độ"]
    end
    Svc --> PG[("Postgres (ParadeDB)<br/>pgvector · pg_search")]
    Workers --> PG
    Svc --> S3[("Lưu trữ tương thích S3<br/>Source File · Figure")]
    Workers --> S3
    Workers --> Temporal[(Temporal)]
    Workers --> Docling["Docling<br/>OCR dự phòng"]
    Svc --> Models["Nhà cung cấp model<br/>chat · embedding · rerank · judge"]
    Svc --> MCP["MCP server bên ngoài"]
    Svc -. trace .-> Langfuse[(Langfuse)]
```

- **Backend Go:** chia tầng (router → handler → service → repository → sqlc),
  Postgres là nguồn dữ liệu gốc duy nhất, migration bằng goose, log có cấu trúc
  bằng zap, Swagger cho mọi route.
- **Eval harness:** một chương trình Python độc lập, chỉ nói chuyện với Trelis
  qua API công khai nên việc đo không thể "ăn gian". Một proxy record/replay
  cho model giúp chạy lại miễn phí và tất định, và một smoke eval 50 câu chạy
  trong CI làm cổng chặn hồi quy (regression gate).
- **Vai trò model:** mỗi vai trò (chat, embedding, rerank, judge, extraction)
  trỏ tới bất kỳ nhà cung cấp nào tương thích OpenAI. Ảnh chụp màn hình dùng
  `deepseek-v4-flash`, `qwen3-embedding-8b` và `cohere/rerank-5-fast`.

## Công nghệ

Go · PostgreSQL (ParadeDB: pgvector, pg_search) · Temporal · S3 (silo / tương thích MinIO) ·
Neo4j · Docling · OpenTelemetry + Langfuse · MCP · React + TypeScript + Vite + Tailwind +
shadcn/ui · Python (uv) · Docker Compose · GitHub Actions · testcontainers

## Lộ trình

Đã xây xong: ingest, truy xuất hybrid và các kỹ thuật xử lý câu hỏi, Pipeline
Answer và Agent Answer, MCP client có Tool Approval, phân quyền theo từng
Document, eval harness với Ablation Matrix, và web app.

Đang làm:

- **GraphRAG:** trích xuất thực thể và quan hệ, hợp nhất thực thể giữa các tài
  liệu và projection sang Neo4j, sau đó là graph search như một Retrieval
  Technique.
- **MCP server:** mở chức năng tìm kiếm của Trelis cho agent khác qua stdio và
  HTTP.
- **Wiki:** tự sinh Summary Page, Entity Page và Index Page, và tìm kiếm ưu
  tiên wiki.
- **OCR:** engine OCR dùng VLM, đo so sánh với Docling, và chú thích ảnh thành
  Chunk tìm kiếm được.
- **Demo:** corpus về thuế thu nhập cá nhân Việt Nam, `make demo`, và Ablation
  Matrix công bố trên GitHub Pages.

## Chạy thử

Yêu cầu: Docker, Go, [uv](https://docs.astral.sh/uv/) cho eval harness và pnpm
cho web app.

```sh
make dev-up    # Postgres, Neo4j, Temporal, lưu trữ S3 và Docling trong Docker
make dev       # Trelis chạy trên máy host, có link engine anydoc và tokenizer đã ghim
make web-dev   # web app tại http://localhost:5173
```

Hoặc `make stack-up` để chạy toàn bộ stack trong Docker, kể cả Trelis và web app
(web app tại http://localhost:3000). Chạy `make help` để xem mọi target.

Cấu hình từng vai trò model bằng `TRELIS_MODELS_<ROLE>_BASE_URL`, `_MODEL` và
`_API_KEY` (ví dụ trong `.local/models.env`, được `make dev` export). Tạo API
key bằng `go run ./cmd/server admin key create <principal>` rồi dán vào web
app, hoặc vào Swagger UI tại http://localhost:8080/swagger/index.html dưới dạng
`Bearer <key>`.

### Tracing

`tracing.enabled` mặc định tắt; `make langfuse-up` chạy một Langfuse local và
`make dev` sẽ gửi trace tới đó khi nó đã chạy. Khi bật
`tracing.capture_content` (mặc định), trace còn chứa prompt, completion và
input/output của tool trong mỗi câu trả lời. **Ai đọc được backend tracing thì
đọc được mọi Document, kể cả Document hạn chế**: quyền truy cập Langfuse là
quyền của operator, nên đừng bao giờ public nó. Bản demo công khai phải tắt
`tracing.capture_content` hoặc dùng Langfuse riêng.

### Kiểm thử

```sh
make test              # unit test Go; không cần Docker, không cần Rust
make test-integration  # HTTP API end to end; cần Docker
make web-test          # test web app
make eval-test         # test eval harness
make eval-smoke        # smoke eval 50 câu, replay từ fixtures
```

Integration test trong [internal/integration](internal/integration) build
Trelis, khởi động Postgres (ParadeDB), Neo4j và
[silo](https://github.com/pgsty/silo) (lưu trữ tương thích S3) bằng
[testcontainers](https://golang.testcontainers.org/), và chỉ điều khiển mỗi
process Trelis qua HTTP API. Không bao giờ gọi model thật: mỗi test có một
provider giả tương thích OpenAI (`modeltest.FakeProvider` trong
[internal/models/modeltest](internal/models/modeltest)) trả lời theo kịch bản
của test.

Test cần một Docker daemon mà user hiện tại truy cập được. Với Podman hoặc
socket không mặc định, đặt `DOCKER_HOST` (và với Podman rootless,
`TESTCONTAINERS_RYUK_DISABLED=true`). Để chạy một test:

```sh
go test -tags integration -count=1 -run TestMe ./internal/integration/
```
