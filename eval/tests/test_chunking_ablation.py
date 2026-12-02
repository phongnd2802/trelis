"""Tests for the chunking-ablation orchestration, with fake instances and Trelis."""

import json

import httpx
import pytest
from fakes import VERSION, version_response

from trelis_eval.cli import _VariantOutcome, main
from trelis_eval.golden import Evidence, GoldenQuestion, write_golden_set
from trelis_eval.instance import ModelUsage, UsageMark
from trelis_eval.prices import ModelPrice, PriceTable


def write_inputs(tmp_path):
    data_dir = tmp_path / "data"
    data_dir.mkdir()
    (data_dir / "corpus.json").write_text(
        json.dumps(
            [
                {
                    "url": "https://example.com/a",
                    "title": "Alpha",
                    "author": None,
                    "source": "Example",
                    "published_at": "2026-01-01",
                    "category": "news",
                    "body": "Alpha body.",
                }
            ]
        ),
        encoding="utf-8",
    )
    golden = [
        GoldenQuestion(
            id="q1",
            question="Question q1?",
            expected_answer="An answer.",
            evidence=(Evidence(source_id="https://example.com/a", fact="f"),),
            slices=("hops-1",),
        )
    ]
    golden_path = tmp_path / "golden.jsonl"
    write_golden_set(golden_path, golden)
    variants = tmp_path / "variants.yaml"
    variants.write_text(
        """
- name: a
  chunking:
    chunk_size: 512
- name: b
  chunking:
    chunk_size: 256
""",
        encoding="utf-8",
    )
    return data_dir, golden_path, variants


def retrieval_chunk():
    return {
        "chunk_id": "chunk-1",
        "document_id": "doc-1",
        "seq": 0,
        "content": "Chunk content.",
        "context_header": "",
        "score": 1.0,
        "scores": {"dense": 1.0},
    }


class FakeTrelis:
    """Answers /version, uploads, polls and /retrieve; can fail one variant's uploads."""

    def __init__(self):
        self.chunking = {}
        self.failing_variant = None
        self.fail_uploads = False
        self.upload_raises = False
        self.document_id = "doc-1"
        self.retrieve_queries = []
        self.uploads = 0
        self.tokenizer = None

    def __call__(self, request):
        path = request.url.path
        if path == "/version":
            data = {**VERSION, "chunking": self.chunking}
            if self.tokenizer is not None:
                data["tokenizer"] = self.tokenizer
            return version_response(data)
        if path == "/documents" and request.method == "POST":
            self.uploads += 1
            if self.upload_raises:
                raise RuntimeError("upload exploded")
            if self.fail_uploads:
                return httpx.Response(
                    500,
                    json={
                        "success": False,
                        "error": {"code": 1000, "message": "upload failed", "details": None},
                    },
                )
            return httpx.Response(
                200,
                json={
                    "success": True,
                    "data": {
                        "id": self.document_id,
                        "title": "Alpha",
                        "file_name": "alpha.md",
                        "parse_status": "pending",
                    },
                },
            )
        if path == f"/documents/{self.document_id}":
            return httpx.Response(
                200,
                json={
                    "success": True,
                    "data": {
                        "id": self.document_id,
                        "title": "Alpha",
                        "file_name": "alpha.md",
                        "parse_status": "completed",
                    },
                },
            )
        if path == "/retrieve":
            body = json.loads(request.content)
            self.retrieve_queries.append(body["query"])
            return httpx.Response(
                200,
                json={"success": True, "data": {"results": [retrieval_chunk()], "trace": []}},
            )
        raise AssertionError(f"unexpected request {request.method} {path}")


class FakeInstance:
    """The real lifecycle's interface, with every side effect recorded."""

    created = []
    server = None
    usage_error = None

    def __init__(self, name, *, extra_env, keep, roles):
        self.name = name
        self.extra_env = dict(extra_env)
        self.keep = keep
        self.roles = roles
        self.base_url = "http://instance.test"
        self.api_key = "instance-key-never-printed"
        self.teardowns = 0
        self.switches = []
        FakeInstance.created.append(self)

    def __enter__(self):
        values = {
            key.removeprefix("TRELIS_CHUNKING_").lower(): value
            for key, value in self.extra_env.items()
            if key.startswith("TRELIS_CHUNKING_")
        }
        chunking = {key: int(value) if value.isdigit() else value for key, value in values.items()}
        # The server reports its whole effective config, including a key the
        # variants file did not set; the header must keep that, not the env.
        chunking.setdefault("strategy", "auto")
        FakeInstance.server.chunking = chunking
        FakeInstance.server.fail_uploads = self.name == FakeInstance.server.failing_variant
        return self

    def __exit__(self, exc_type, exc, traceback):
        self.teardowns += 1
        return False

    def mark(self):
        return UsageMark(0)

    def usage(self, mark):
        if FakeInstance.usage_error is not None:
            raise FakeInstance.usage_error
        return (
            ModelUsage(
                role="embedding",
                model="text-embedding-3-small",
                calls=1,
                prompt_tokens=100,
                total_tokens=100,
            ),
        )

    def switch_models(self, mode):
        self.switches.append(mode)


@pytest.fixture
def fakes(monkeypatch):
    server = FakeTrelis()
    FakeInstance.created = []
    FakeInstance.server = server
    FakeInstance.usage_error = None
    monkeypatch.setattr("trelis_eval.cli.IsolatedInstance", FakeInstance)
    yield server
    monkeypatch.undo()


def run(tmp_path, data_dir, golden_path, variants, *extra, out=None):
    return main(
        [
            "chunking-ablation",
            "--variants",
            str(variants),
            "--golden-set",
            str(golden_path),
            "--data-dir",
            str(data_dir),
            "--out",
            str(out or tmp_path / "out"),
            "--model-mode",
            "record",
            *extra,
        ],
        transport=httpx.MockTransport(FakeInstance.server),
    )


def test_a_failed_variant_does_not_stop_the_next(tmp_path, fakes, capsys):
    data_dir, golden_path, variants = write_inputs(tmp_path)
    fakes.failing_variant = "chunk_a"

    code = run(tmp_path, data_dir, golden_path, variants, "--config", "dense")

    assert code == 1
    assert [instance.name for instance in FakeInstance.created] == ["chunk_a", "chunk_b"]
    assert [instance.teardowns for instance in FakeInstance.created] == [1, 1]
    assert FakeInstance.created[0].switches == []
    assert FakeInstance.created[1].switches == ["record"]
    assert not (tmp_path / "out" / "a" / "dense.jsonl").exists()
    header = json.loads(
        (tmp_path / "out" / "b" / "dense.jsonl").read_text(encoding="utf-8").splitlines()[0]
    )
    assert header["variant"] == "b"
    assert header["server"]["chunking"] == {"chunk_size": 256, "strategy": "auto"}
    manifest = (tmp_path / "out" / "b" / "manifest.jsonl").read_text(encoding="utf-8")
    assert json.loads(manifest)["status"] == "completed"
    output = capsys.readouterr()
    assert "a: failed documents=0" in output.out
    assert "b: ok documents=1 embedding_tokens=100 cost=unpriced" in output.out
    assert "reason=" in output.out
    assert "instance-key-never-printed" not in output.out + output.err


def test_an_estimating_server_starts_no_ingest(tmp_path, fakes, capsys):
    data_dir, golden_path, variants = write_inputs(tmp_path)
    fakes.tokenizer = {"name": "estimate"}

    code = run(tmp_path, data_dir, golden_path, variants)

    assert code == 1
    assert fakes.uploads == 0
    output = capsys.readouterr()
    assert "without the real tokenizer" in output.out
    assert "-tags hftokenizers" in output.out
    assert "reason=" in output.out


def test_a_failed_ingest_still_reports_usage_logged_before_it(tmp_path, fakes, capsys):
    data_dir, golden_path, _ = write_inputs(tmp_path)
    variants = tmp_path / "one.yaml"
    variants.write_text("- name: a\n  chunking: {chunk_size: 512}\n", encoding="utf-8")
    fakes.upload_raises = True

    code = run(tmp_path, data_dir, golden_path, variants)

    assert code == 1
    output = capsys.readouterr()
    assert "a: failed documents=0 embedding_tokens=100 cost=unpriced" in output.out
    assert "upload exploded" in output.out


def test_a_usage_read_error_in_the_fallback_prints_a_warning(tmp_path, fakes, capsys):
    data_dir, golden_path, _ = write_inputs(tmp_path)
    variants = tmp_path / "one.yaml"
    variants.write_text("- name: a\n  chunking: {chunk_size: 512}\n", encoding="utf-8")
    fakes.upload_raises = True
    FakeInstance.usage_error = OSError("usage log unavailable")

    code = run(tmp_path, data_dir, golden_path, variants)

    assert code == 1
    output = capsys.readouterr()
    assert "cannot read embedding usage" in output.err
    assert "usage log unavailable" in output.err
    assert "a: failed documents=0 embedding_tokens=0" in output.out


def test_embedding_tokens_and_cost_use_the_same_count():
    prices = PriceTable(
        currency="USD",
        models={"m": ModelPrice(input_per_million=2.0, output_per_million=0.0)},
    )
    outcome = _VariantOutcome(name="a")

    outcome.apply_embedding_usage(
        (
            ModelUsage(
                role="embedding",
                model="m",
                calls=2,
                prompt_tokens=10,
                total_tokens=15,
            ),
        ),
        prices,
    )

    assert outcome.embedding_tokens == 10
    assert outcome.embedding_cost == pytest.approx(10 * 2.0 / 1_000_000)


def test_two_configs_write_one_file_per_variant_and_config(tmp_path, fakes):
    data_dir, golden_path, variants = write_inputs(tmp_path)

    code = run(
        tmp_path,
        data_dir,
        golden_path,
        variants,
        "--config",
        "dense",
        "--config",
        "bm25",
    )

    assert code == 0
    out = tmp_path / "out"
    assert sorted(path.name for path in (out / "a").iterdir()) == [
        "bm25.jsonl",
        "dense.jsonl",
        "manifest.jsonl",
    ]
    for variant, size in (("a", 512), ("b", 256)):
        for config in ("dense", "bm25"):
            lines = [
                json.loads(line)
                for line in (out / variant / f"{config}.jsonl")
                .read_text(encoding="utf-8")
                .splitlines()
            ]
            assert lines[0]["variant"] == variant
            assert lines[0]["server"]["chunking"] == {"chunk_size": size, "strategy": "auto"}
            assert lines[-1]["counts"]["scored"] == 1
    assert [instance.teardowns for instance in FakeInstance.created] == [1, 1]


def test_keep_is_passed_to_the_instance(tmp_path, fakes):
    data_dir, golden_path, _ = write_inputs(tmp_path)
    variants = tmp_path / "one.yaml"
    variants.write_text("- name: a\n  chunking: {chunk_size: 512}\n", encoding="utf-8")

    code = run(tmp_path, data_dir, golden_path, variants, "--keep")

    assert code == 0
    assert [instance.keep for instance in FakeInstance.created] == [True]


def test_keep_refuses_more_than_one_variant_before_starting(tmp_path, fakes, capsys):
    data_dir, golden_path, variants = write_inputs(tmp_path)

    code = run(tmp_path, data_dir, golden_path, variants, "--keep")

    assert code == 1
    assert FakeInstance.created == []
    assert "one variant" in capsys.readouterr().err


def test_chat_and_rerank_are_routed_only_when_asked(tmp_path, fakes):
    data_dir, golden_path, _ = write_inputs(tmp_path)
    variants = tmp_path / "one.yaml"
    variants.write_text("- name: a\n  chunking: {chunk_size: 512}\n", encoding="utf-8")

    assert run(tmp_path, data_dir, golden_path, variants) == 0
    assert FakeInstance.created[0].roles == ()

    FakeInstance.created = []
    assert run(tmp_path, data_dir, golden_path, variants, "--chat", out=tmp_path / "out-chat") == 0
    assert set(FakeInstance.created[0].roles) == {"chat"}

    FakeInstance.created = []
    assert (
        run(tmp_path, data_dir, golden_path, variants, "--rerank", out=tmp_path / "out-rerank") == 0
    )
    assert set(FakeInstance.created[0].roles) == {"rerank"}

    FakeInstance.created = []
    assert (
        run(
            tmp_path,
            data_dir,
            golden_path,
            variants,
            "--chat",
            "--rerank",
            out=tmp_path / "out-both",
        )
        == 0
    )
    assert set(FakeInstance.created[0].roles) == {"chat", "rerank"}


def test_an_invalid_variants_file_starts_no_instance(tmp_path, fakes, capsys):
    data_dir, golden_path, _ = write_inputs(tmp_path)
    variants = tmp_path / "bad.yaml"
    variants.write_text("- name: Bad\n  chunking: {chunk_size: 512}\n", encoding="utf-8")

    code = run(tmp_path, data_dir, golden_path, variants)

    assert code == 1
    assert FakeInstance.created == []
    assert "must match" in capsys.readouterr().err


def test_a_golden_source_missing_from_the_corpus_starts_no_instance(tmp_path, fakes, capsys):
    data_dir, _, variants = write_inputs(tmp_path)
    golden_path = tmp_path / "other-golden.jsonl"
    write_golden_set(
        golden_path,
        [
            GoldenQuestion(
                id="q1",
                question="Question q1?",
                expected_answer="An answer.",
                evidence=(Evidence(source_id="https://example.com/missing", fact="f"),),
                slices=("hops-1",),
            )
        ],
    )

    code = run(tmp_path, data_dir, golden_path, variants)

    assert code == 1
    assert FakeInstance.created == []
    assert "not in corpus.json" in capsys.readouterr().err


def test_an_existing_result_file_is_not_replaced(tmp_path, fakes, capsys):
    data_dir, golden_path, variants = write_inputs(tmp_path)
    path = tmp_path / "out" / "a" / "dense.jsonl"
    path.parent.mkdir(parents=True)
    path.write_text("keep me\n", encoding="utf-8")

    code = run(tmp_path, data_dir, golden_path, variants, "--config", "dense")

    assert code == 1
    assert FakeInstance.created == []
    assert path.read_text(encoding="utf-8") == "keep me\n"
    assert "already exist" in capsys.readouterr().err
