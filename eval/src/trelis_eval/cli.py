"""The trelis-eval command line."""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
import time
from collections import Counter
from collections.abc import Callable, Iterator, Mapping, Sequence
from contextlib import AbstractContextManager, ExitStack, contextmanager, nullcontext
from dataclasses import dataclass, replace
from pathlib import Path

import httpx

from .ablation_run import (
    HARNESS_VERSION,
    MAX_CONCURRENCY,
    AblationAborted,
    AblationRun,
    AblationRunFile,
    AnswerMode,
    GoldenSetRef,
    Manifest,
    ManifestRef,
    ModelMode,
    QuestionStatus,
    RetrievalConfig,
    RunKind,
    TokenizerRefusal,
    default_run_id,
    file_sha256,
    load_ablation_run,
    load_manifest,
    parse_retrieval_config,
    run_ablation,
    run_answer_ablation,
    step_latencies,
    write_ablation_run,
)
from .access import principal_keys
from .adversarial import AdversarialSet, load_adversarial_set, setup_set
from .calibration import (
    DEFAULT_SAMPLE_SEED,
    DEFAULT_SAMPLE_SIZE,
    LabelSample,
    check_resume,
    load_calibration,
    load_label_file,
    new_label_file,
    sample_questions,
    store_calibration,
)
from .chunking import ChunkingVariant, load_variants
from .client import TrelisClient, TrelisError, estimate_tokenizer_refusal
from .gate import DEFAULT_MAX_DROP, DEFAULT_METRICS, evaluate_gate, format_gate
from .golden import GoldenQuestion, GoldenSetError, load_golden_set, write_golden_set
from .graders import build_graders, default_grader_names, graders_need_judge
from .ingest import IngestRecord, IngestStatus, ingest, write_manifest
from .instance import IsolatedInstance, ModelUsage
from .judge import Judge, JudgeClient
from .judge_specs import JudgeSpec, default_judge_specs
from .labelling import label_questions
from .model_proxy import (
    DEFAULT_FAKE_DIMENSIONS,
    FixtureError,
    FixtureStore,
    ProxyConfig,
    ProxyMode,
    base_url_lines,
    parse_fakes,
    parse_listen,
    parse_upstreams,
    serve,
)
from .multihop import (
    DATA_REVISION,
    BenchmarkDocument,
    MultiHopDataError,
    fetch,
    load_corpus,
    load_questions,
    select_evidence_documents,
    select_subset,
    stratified_sample,
    to_golden_set,
)
from .prices import PriceTable, load_prices
from .regrade import plan_regrades, regrade_targets, required_grader_names
from .report import build_matrix, render_html, render_markdown

DEFAULT_DATA_DIR = Path("eval/data/multihop-rag")
DEFAULT_BASE_URL = "http://localhost:8080"
DEFAULT_PRICES = Path(__file__).resolve().parents[2] / "prices.toml"
"""The committed price table, resolved from the eval project directory."""

DEFAULT_CALIBRATION = Path(__file__).resolve().parents[2] / "judges" / "calibration.jsonl"
"""The committed Calibration file, keyed by Judge Fingerprint."""

MODEL_MODE_ENV = "TRELIS_EVAL_MODEL_MODE"
"""The environment variable a run reads its model mode from."""

RUN_MODEL_MODES = tuple(mode for mode in ModelMode if mode is not ModelMode.UNKNOWN)
"""The model modes a run may record; ``unknown`` only describes older results files."""

DEFAULT_REQUEST_TIMEOUT = 120.0
"""Seconds one POST /retrieve may take. Trelis embeds the query with a hosted
model inside the request, and a slow provider answer must not turn into a
question error that biases the means."""


class CliError(RuntimeError):
    """A command cannot run, with a message meant for the person running it."""


def main(
    argv: Sequence[str] | None = None,
    *,
    transport: httpx.BaseTransport | None = None,
) -> int:
    """Run one command and return its exit code (0 on success)."""
    args = _build_parser().parse_args(argv)
    try:
        return args.handler(args, transport)
    except (
        GoldenSetError,
        MultiHopDataError,
        TrelisError,
        CliError,
        FixtureError,
        ValueError,
        OSError,
        httpx.HTTPError,
    ) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1


def _build_parser() -> argparse.ArgumentParser:
    """Build the argparse tree for all trelis-eval commands."""
    parser = argparse.ArgumentParser(
        prog="trelis-eval",
        description="External eval harness for Trelis, over the public HTTP API.",
    )
    commands = parser.add_subparsers(dest="command", required=True)

    multihop = commands.add_parser("multihop", help="work with the MultiHop-RAG Benchmark Corpus")
    multihop_commands = multihop.add_subparsers(dest="multihop_command", required=True)

    fetch_command = multihop_commands.add_parser(
        "fetch", help="download corpus.json and MultiHopRAG.json"
    )
    fetch_command.add_argument("--data-dir", type=Path, default=DEFAULT_DATA_DIR)
    fetch_command.add_argument(
        "--revision",
        default=DATA_REVISION,
        help=f"MultiHop-RAG dataset commit to download (default: {DATA_REVISION})",
    )
    fetch_command.set_defaults(handler=_run_fetch)

    golden_command = multihop_commands.add_parser(
        "golden", help="write the full MultiHop-RAG Golden Set"
    )
    golden_command.add_argument("--data-dir", type=Path, default=DEFAULT_DATA_DIR)
    golden_command.add_argument("--out", type=Path, required=True)
    golden_command.set_defaults(handler=_run_multihop_golden)

    ingest_command = multihop_commands.add_parser(
        "ingest",
        help="ingest a subset into Trelis, wait for it, and write the Golden Set and manifest",
        epilog=(
            "A re-run finds earlier uploads through duplicate detection: a Document "
            "that failed before is reported failed again, and --principals/--groups "
            "do not change an existing Access List."
        ),
    )
    ingest_command.add_argument("--data-dir", type=Path, default=DEFAULT_DATA_DIR)
    ingest_command.add_argument(
        "--questions", type=_positive_int, required=True, help="number of Golden questions"
    )
    ingest_command.add_argument(
        "--extra-docs", type=_non_negative_int, default=0, help="distractor documents"
    )
    ingest_command.add_argument("--seed", type=int, default=0, help="selection seed")
    ingest_command.add_argument(
        "--sample",
        choices=("first", "stratified"),
        default="first",
        help="take the first questions or a question-type-stratified sample",
    )
    ingest_command.add_argument(
        "--principals", default="", help="comma-separated Principal names for the Access List"
    )
    ingest_command.add_argument(
        "--groups", default="", help="comma-separated Group names for the Access List"
    )
    ingest_command.add_argument("--golden-out", type=Path, help="subset Golden Set JSONL path")
    ingest_command.add_argument("--manifest-out", type=Path, help="manifest JSONL path")
    ingest_command.add_argument(
        "--poll-interval", type=float, default=1.0, help="seconds between Document polls"
    )
    ingest_command.add_argument(
        "--timeout", type=float, default=300.0, help="seconds to wait for every Document"
    )
    ingest_command.add_argument(
        "--base-url", default=None, help="Trelis base URL (default: $TRELIS_BASE_URL)"
    )
    ingest_command.set_defaults(handler=_run_ingest)

    golden_cli = commands.add_parser("golden", help="work with Golden Set files")
    golden_commands = golden_cli.add_subparsers(dest="golden_command", required=True)
    validate_command = golden_commands.add_parser(
        "validate", help="validate a Golden Set and print its Slice counts"
    )
    validate_command.add_argument("path", type=Path)
    validate_command.set_defaults(handler=_run_golden_validate)

    retrieval = commands.add_parser("retrieval", help="run retrieval ablations")
    retrieval_commands = retrieval.add_subparsers(dest="retrieval_command", required=True)
    run_command = retrieval_commands.add_parser(
        "run", help="score a Golden Set under one or more Retrieval Configs"
    )
    _add_run_options(
        run_command,
        request_help=("seconds to wait for one POST /retrieve, including Trelis's own model call"),
    )
    run_command.set_defaults(handler=_run_retrieval)

    answer = commands.add_parser("answer", help="run answer ablations")
    answer_commands = answer.add_subparsers(dest="answer_command", required=True)
    answer_run = answer_commands.add_parser(
        "run", help="ask a Golden Set and grade the answers under one or more Retrieval Configs"
    )
    _add_run_options(
        answer_run,
        request_help=(
            "seconds to wait for one POST /answer or one judge call, including Trelis's "
            "own model call"
        ),
    )
    answer_run.add_argument(
        "--graders",
        default=None,
        help="comma-separated Grader names (default: every registered Grader)",
    )
    answer_run.add_argument(
        "--judge-base-url",
        default=None,
        help="judge base URL (default: $TRELIS_EVAL_JUDGE_BASE_URL); the model comes "
        "from each Grader's Judge Spec in eval/judges",
    )
    answer_run.set_defaults(handler=_run_answer)

    answer_regrade = answer_commands.add_parser(
        "regrade",
        help="re-grade a kept answer Ablation Run without asking Trelis again",
        epilog=(
            "Each cited Chunk is read back with GET /chunks/{id} as "
            "TRELIS_API_KEY, so the Graders see the sources the original "
            "grading saw. --out is a directory; one regraded file per RESULTS "
            "keeps the input's name and differs only in its re-run Grades and "
            "the header's regraded_at, regraded_from and judge_model. A cited "
            "Chunk that can no longer be read makes that question's "
            "faithfulness and citation_precision Grades a grader_error; the "
            "run continues, and unanswered or errored questions are copied "
            "through."
        ),
    )
    answer_regrade.add_argument(
        "results",
        type=Path,
        nargs="*",
        metavar="RESULTS",
        help="answer Ablation Run results files to re-grade",
    )
    answer_regrade.add_argument(
        "--golden",
        type=Path,
        default=None,
        help="Golden Set to check every run against (default: the path each run recorded)",
    )
    answer_regrade.add_argument(
        "--graders",
        default=None,
        help="comma-separated Grader names (default: the Graders each run recorded)",
    )
    answer_regrade.add_argument(
        "--judge-base-url",
        default=None,
        help="judge base URL (default: $TRELIS_EVAL_JUDGE_BASE_URL); the model comes "
        "from each Grader's Judge Spec in eval/judges",
    )
    answer_regrade.add_argument(
        "--concurrency",
        type=_concurrency,
        default=1,
        help=f"questions in flight at once, 1 to {MAX_CONCURRENCY} (default: 1)",
    )
    answer_regrade.add_argument(
        "--request-timeout",
        type=_positive_float,
        default=DEFAULT_REQUEST_TIMEOUT,
        help=(
            "seconds to wait for one GET /chunks/{id} or one judge call, including "
            "the provider's own call"
        ),
    )
    answer_regrade.add_argument(
        "--out",
        type=Path,
        default=None,
        help="directory for the regraded results files (same file names as the inputs)",
    )
    answer_regrade.add_argument(
        "--base-url", default=None, help="Trelis base URL (default: $TRELIS_BASE_URL)"
    )
    answer_regrade.add_argument(
        "--api-key-env",
        default="TRELIS_API_KEY",
        metavar="NAME",
        help=(
            "environment variable holding the Trelis API key (default: TRELIS_API_KEY); "
            "use TRELIS_EVAL_KEY_<NAME> to regrade as another Principal"
        ),
    )
    answer_regrade.set_defaults(handler=_run_answer_regrade)

    chunking = commands.add_parser(
        "chunking-ablation",
        help="ingest the Corpus per chunking variant and score each variant",
        epilog=(
            "For each variant the command starts an isolated Trelis with its own "
            "database and Temporal queues, ingests every Benchmark Corpus Document, "
            "switches the model proxy to --model-mode, and writes one Retrieval "
            "Ablation Run per --config under OUT/<variant>/. The chunking config in "
            "each header comes from the server's GET /version, so a key the server "
            "ignored cannot be misreported. A failed variant is reported and the "
            "next one still runs; the exit code is 1 when any variant failed."
        ),
    )
    chunking.add_argument(
        "--variants",
        type=Path,
        required=True,
        help="YAML list of {name, chunking} variants, validated before anything starts",
    )
    chunking.add_argument(
        "--golden-set",
        type=Path,
        required=True,
        help="Golden Set to score against the instance's ingested Corpus",
    )
    chunking.add_argument(
        "--data-dir",
        type=Path,
        default=DEFAULT_DATA_DIR,
        help=f"Benchmark Corpus directory with corpus.json (default: {DEFAULT_DATA_DIR})",
    )
    _add_ablation_options(
        chunking,
        request_help=("seconds to wait for one POST /retrieve, including Trelis's own model call"),
        model_modes=(ModelMode.RECORD, ModelMode.REPLAY),
        config_help="Retrieval Techniques joined with '+' (repeatable; default: dense)",
        model_mode_help="where query-time model calls come from (default: "
        "$TRELIS_EVAL_MODEL_MODE); ingest embeddings are always paid",
    )
    chunking.add_argument(
        "--out",
        type=Path,
        required=True,
        help="directory for <variant>/manifest.jsonl and <variant>/<config>.jsonl",
    )
    chunking.add_argument(
        "--ingest-timeout",
        type=_positive_float,
        default=1800.0,
        help="seconds to wait for every Document to finish ingest (default: 1800)",
    )
    chunking.add_argument(
        "--rerank",
        action="store_true",
        help="route the rerank role through the proxy too",
    )
    chunking.add_argument(
        "--chat",
        action="store_true",
        help="route the chat role through the proxy too (query rewrite, decomposition and HyDE)",
    )
    chunking.add_argument(
        "--keep",
        action="store_true",
        help="leave the instance up after its variant for debugging (one variant only)",
    )
    chunking.set_defaults(handler=_run_chunking_ablation)

    adversarial = commands.add_parser(
        "adversarial", help="set up an adversarial access set and its Leakage probes"
    )
    adversarial_commands = adversarial.add_subparsers(dest="adversarial_command", required=True)
    adversarial_setup = adversarial_commands.add_parser(
        "setup",
        help="upload a versioned access set's Documents and write their manifest",
        epilog=(
            "The set's Principals, Groups and membership come from "
            "scripts/eval-access-setup.sh, and each Principal's key is read from "
            "TRELIS_EVAL_KEY_<NAME> in the environment. A re-run reuses an earlier "
            "upload (409) and replaces every Access List, so it converges on the "
            "versioned set. Trelis has no Figures route yet (#106), so the manifest "
            "records no figure ids and the figures probe runs zero times."
        ),
    )
    adversarial_setup.add_argument(
        "--set",
        type=Path,
        required=True,
        help="versioned access set directory (access.toml, documents/, golden.jsonl)",
    )
    adversarial_setup.add_argument(
        "--manifest-out", type=Path, required=True, help="manifest JSONL to write"
    )
    adversarial_setup.add_argument(
        "--config",
        default="dense",
        metavar="TECHNIQUES",
        help="Retrieval Techniques used to learn each Document's Chunk ids (default: dense)",
    )
    adversarial_setup.add_argument(
        "--poll-interval",
        type=_non_negative_float,
        default=1.0,
        help="seconds between ingest polls (default: 1)",
    )
    adversarial_setup.add_argument(
        "--timeout",
        type=_positive_float,
        default=300.0,
        help="seconds to wait for every Document to finish ingest (default: 300)",
    )
    adversarial_setup.add_argument(
        "--request-timeout",
        type=_positive_float,
        default=DEFAULT_REQUEST_TIMEOUT,
        help="seconds to wait for one setup request",
    )
    adversarial_setup.add_argument(
        "--base-url", default=None, help="Trelis base URL (default: $TRELIS_BASE_URL)"
    )
    adversarial_setup.set_defaults(handler=_run_adversarial_setup)

    calibrate = commands.add_parser(
        "calibrate",
        help="measure judge-based Graders against human labels",
    )
    calibrate_commands = calibrate.add_subparsers(dest="calibrate_command", required=True)
    label_command = calibrate_commands.add_parser(
        "label",
        help="label a seeded, stratified sample of an answer Ablation Run",
        epilog=(
            "For each sampled answer the command shows the question, the expected "
            "answer, the answer and its cited sources, but never a Grade or its "
            "rationale. Answer y (pass), n (fail), s (skip this label) or q (save and "
            "quit). The label file is rewritten atomically after every question, so "
            "the same command resumes at the first unlabelled question."
        ),
    )
    label_command.add_argument(
        "--run", type=Path, required=True, help="answer Ablation Run results file"
    )
    label_command.add_argument(
        "--labels-out", type=Path, required=True, help="label file to write or resume"
    )
    label_command.add_argument(
        "--size",
        type=_positive_int,
        default=DEFAULT_SAMPLE_SIZE,
        help=f"sampled questions (default: {DEFAULT_SAMPLE_SIZE})",
    )
    label_command.add_argument(
        "--seed",
        type=int,
        default=DEFAULT_SAMPLE_SEED,
        help=f"sampling seed (default: {DEFAULT_SAMPLE_SEED})",
    )
    label_command.add_argument(
        "--labeller", default="", help="free text recorded in the label file header"
    )
    label_command.add_argument(
        "--base-url",
        default=None,
        help="Trelis base URL for reading cited Chunks (default: $TRELIS_BASE_URL)",
    )
    label_command.set_defaults(handler=_run_calibrate_label)

    store_command = calibrate_commands.add_parser(
        "store",
        help="store a label file's agreement under each Judge Fingerprint",
        epilog=(
            "A run written by schema 4 names its Graders' fingerprints; an older "
            "run is attributed to the current spec only when its judge_model and "
            "recorded Grader version match, and the entry is marked inferred."
        ),
    )
    store_command.add_argument(
        "--labels", type=Path, required=True, help="label file to measure and store"
    )
    store_command.add_argument(
        "--calibration",
        type=Path,
        default=DEFAULT_CALIBRATION,
        help=f"Calibration file to upsert (default: {DEFAULT_CALIBRATION})",
    )
    store_command.add_argument(
        "--seed", type=_non_negative_int, default=1, help="bootstrap RNG seed (default: 1)"
    )
    store_command.add_argument(
        "--resamples",
        type=_positive_int,
        default=10000,
        help="bootstrap resamples per Grader (default: 10000)",
    )
    store_command.set_defaults(handler=_run_calibrate_store)

    report_command = commands.add_parser(
        "report",
        help="build the Ablation Matrix report from Ablation Run results files",
        epilog=(
            "Reads results and label files only: no HTTP request and no API key. "
            "The same files and seed write byte-identical ablation-matrix.md and "
            "ablation-matrix.html."
        ),
    )
    report_command.add_argument(
        "results",
        type=Path,
        nargs="+",
        metavar="RESULTS",
        help="results JSONL files, or directories of *.jsonl (sorted by name)",
    )
    report_command.add_argument(
        "--seed", type=_non_negative_int, default=1, help="bootstrap RNG seed (default: 1)"
    )
    report_command.add_argument(
        "--resamples",
        type=_positive_int,
        default=10000,
        help="bootstrap resamples per metric and latency percentile (default: 10000)",
    )
    report_command.add_argument(
        "--prices",
        type=Path,
        default=None,
        help="price table TOML (default: eval/prices.toml when it exists)",
    )
    report_command.add_argument(
        "--labels",
        type=Path,
        action="append",
        default=[],
        metavar="FILE",
        help="label file to add a Judge Calibration table for (repeatable)",
    )
    report_command.add_argument(
        "--calibration",
        type=Path,
        default=None,
        help=f"Calibration file for the Judges table (default: {DEFAULT_CALIBRATION})",
    )
    report_command.add_argument(
        "--calibration-tolerance",
        type=_non_negative_float,
        default=0.05,
        help="agreement drop below the previous major's best that reads as regressed "
        "(default: 0.05)",
    )
    report_command.add_argument(
        "--out-dir",
        type=Path,
        default=Path("eval/reports"),
        help="directory for ablation-matrix.md and ablation-matrix.html",
    )
    report_command.add_argument(
        "--force",
        action="store_true",
        help="replace a report in --out-dir that was built from another Golden Set",
    )
    report_command.set_defaults(handler=_run_report)

    gate_command = commands.add_parser(
        "gate",
        help="fail when a gated metric dropped against a baseline Ablation Run",
        epilog=(
            "Runs are matched by Retrieval Config and kind (retrieval or answer). "
            "A missing or empty baseline passes with a 'no baseline yet' line, and "
            "a candidate run missing a gated metric fails. Reads results files only."
        ),
    )
    gate_command.add_argument(
        "--baseline",
        type=Path,
        default=None,
        metavar="DIR",
        help="baseline results file or directory of results files",
    )
    gate_command.add_argument(
        "--candidate",
        type=Path,
        default=None,
        metavar="DIR",
        help="candidate results file or directory of results files",
    )
    gate_command.add_argument(
        "--max-drop",
        type=_non_negative_float,
        default=DEFAULT_MAX_DROP,
        help=f"largest allowed drop per metric (default: {DEFAULT_MAX_DROP})",
    )
    gate_command.add_argument(
        "--metrics",
        default=",".join(DEFAULT_METRICS),
        help="comma-separated metric names, a Grader name included "
        f"(default: {','.join(DEFAULT_METRICS)})",
    )
    gate_command.set_defaults(handler=_run_gate)

    proxy = commands.add_parser(
        "proxy",
        help="run the OpenAI-compatible record/replay proxy for model calls",
        epilog=(
            "Trelis posts to {base_url}/embeddings, /chat/completions, /responses or "
            "/rerank, so point each role's base_url at http://<listen>/<role>. Each "
            "--upstream names the provider one role forwards to. `proxy fixtures` "
            "lists the recorded fixtures per role and model instead of serving."
        ),
    )
    proxy.add_argument(
        "--mode",
        choices=[mode.value for mode in ProxyMode],
        help="record paid calls once, replay fixtures only, or forward without saving "
        "(required unless a subcommand is given)",
    )
    proxy.add_argument(
        "--upstream",
        action="append",
        default=[],
        metavar="ROLE=URL",
        help="provider base URL for one role (repeatable), "
        "e.g. embedding=https://openrouter.ai/api/v1",
    )
    proxy.add_argument(
        "--fake",
        action="append",
        default=[],
        metavar="ROLE",
        help="answer the embedding role locally with deterministic fake embeddings, "
        "without a provider or a fixture (only embedding; repeatable as a set)",
    )
    proxy.add_argument(
        "--fake-dimensions",
        type=_positive_int,
        default=None,
        help=f"vector length a fake embedding role answers with "
        f"(default: {DEFAULT_FAKE_DIMENSIONS})",
    )
    proxy.add_argument(
        "--fixtures",
        type=Path,
        default=Path("eval/fixtures/models"),
        help="fixture tree (default: eval/fixtures/models)",
    )
    proxy.add_argument(
        "--usage-log",
        type=Path,
        default=None,
        metavar="PATH",
        help="append one JSON line per answered call with its role, model and token usage",
    )
    proxy.add_argument(
        "--listen",
        default="127.0.0.1:4100",
        help="host:port to listen on (default: 127.0.0.1:4100)",
    )
    proxy.set_defaults(handler=_run_proxy)

    proxy_commands = proxy.add_subparsers(dest="proxy_command")
    fixtures_command = proxy_commands.add_parser(
        "fixtures",
        help="list the recorded fixtures per role and model",
        description=(
            "Print one line per role and request model with the number of "
            "fixtures recorded for it, without starting the proxy. A fixture "
            "whose request names no model is listed as (no model). With "
            "--json, print a JSON array of {role, model, count} entries instead."
        ),
    )
    fixtures_command.add_argument(
        "--fixtures",
        type=Path,
        default=Path("eval/fixtures/models"),
        help="fixture tree (default: eval/fixtures/models)",
    )
    fixtures_command.add_argument(
        "--json",
        action="store_true",
        help="print a JSON array of {role, model, count} entries instead of text",
    )
    fixtures_command.set_defaults(handler=_run_proxy_fixtures)

    return parser


def _add_run_options(parser: argparse.ArgumentParser, *, request_help: str) -> None:
    """Add the Golden Set, config, throughput and output options a run shares."""
    parser.add_argument("--golden", type=Path, required=True)
    parser.add_argument("--manifest", type=Path, required=True)
    _add_ablation_options(parser, request_help=request_help)
    parser.add_argument(
        "--out-dir", type=Path, default=Path("eval/runs"), help="directory for results files"
    )
    parser.add_argument(
        "--run-id", default=None, help="results directory name (default: UTC timestamp)"
    )
    parser.add_argument(
        "--base-url", default=None, help="Trelis base URL (default: $TRELIS_BASE_URL)"
    )


def _add_ablation_options(
    parser: argparse.ArgumentParser,
    *,
    request_help: str,
    model_modes: Sequence[ModelMode] = RUN_MODEL_MODES,
    config_help: str = (
        "Retrieval Techniques joined with '+' (repeatable; default: dense); prefix "
        "'agent:' for an Agent Answer (answer run only)"
    ),
    model_mode_help: str = (
        "where model answers come from (default: $TRELIS_EVAL_MODEL_MODE); "
        "latency is reported only for live and passthrough runs"
    ),
) -> None:
    """Add the config, throughput and model-mode options every ablation shares."""
    parser.add_argument(
        "--config",
        action="append",
        dest="configs",
        metavar="TECHNIQUES",
        help=config_help,
    )
    parser.add_argument(
        "--model-mode",
        choices=[mode.value for mode in model_modes],
        help=model_mode_help,
    )
    parser.add_argument(
        "--top-k",
        type=int,
        default=10,
        help="Chunks to retrieve per question, between 10 and 100",
    )
    parser.add_argument(
        "--concurrency",
        type=_concurrency,
        default=1,
        help=f"questions in flight at once, 1 to {MAX_CONCURRENCY} (recorded in the results "
        "header, since latency is measured under it)",
    )
    parser.add_argument(
        "--max-consecutive-errors",
        type=_non_negative_int,
        default=10,
        help="abort a config after this many question errors in a row, 0 disables (default: 10)",
    )
    parser.add_argument(
        "--request-timeout",
        type=_positive_float,
        default=DEFAULT_REQUEST_TIMEOUT,
        help=request_help,
    )


def _run_fetch(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Download the MultiHop-RAG files, verifying the pinned hashes."""
    del transport
    for path in fetch(args.data_dir, revision=args.revision):
        print(path)
    return 0


def _run_multihop_golden(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Write the full MultiHop-RAG Golden Set as JSONL."""
    del transport
    questions = load_questions(args.data_dir / "MultiHopRAG.json")
    golden = to_golden_set(questions)
    write_golden_set(args.out, golden)
    print(f"Wrote {len(golden)} Golden questions to {args.out}")
    return 0


def _run_golden_validate(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Load a Golden Set with validation and print its Slice counts."""
    del transport
    questions = load_golden_set(args.path)
    slices = Counter(name for question in questions for name in question.slices)
    print(f"Golden Set: {len(questions)} questions")
    for name in sorted(slices):
        print(f"  {name}: {slices[name]}")
    return 0


def _run_ingest(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Ingest the selected subset, then write its Golden Set and manifest."""
    base_url, api_key = _connection(args.base_url)
    documents = load_corpus(args.data_dir / "corpus.json")
    questions = load_questions(args.data_dir / "MultiHopRAG.json")
    golden = to_golden_set(questions)
    if args.sample == "stratified":
        selected_questions = stratified_sample(golden, args.questions, args.seed)
        selected_documents = select_evidence_documents(
            documents, selected_questions, args.extra_docs, args.seed
        )
    else:
        selected_questions, selected_documents = select_subset(
            documents, golden, args.questions, args.extra_docs, args.seed
        )

    with TrelisClient(base_url, api_key, transport=transport) as client:
        records = ingest(
            client,
            selected_documents,
            _comma_separated(args.principals),
            _comma_separated(args.groups),
            args.poll_interval,
            args.timeout,
        )

    golden_out = args.golden_out or args.data_dir / "subset-golden.jsonl"
    manifest_out = args.manifest_out or args.data_dir / "manifest.jsonl"
    write_golden_set(golden_out, selected_questions)
    write_manifest(manifest_out, records)
    _print_summary(records, golden_out, manifest_out, len(selected_questions))
    if any(
        record.status in (IngestStatus.FAILED, IngestStatus.ERROR, IngestStatus.TIMEOUT)
        for record in records
    ):
        return 1
    return 0


PerConfigRun = Callable[
    [
        TrelisClient,
        Mapping[str, TrelisClient],
        RetrievalConfig,
        Sequence[GoldenQuestion],
        Manifest,
    ],
    AblationRun,
]
JudgeContextFactory = Callable[[], AbstractContextManager[Mapping[str, Judge] | None]]


def _run_retrieval(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Run every Retrieval Config in turn and write one results file each."""
    model_mode = _model_mode(args)
    configs = _run_configs(args, allow_agent=False)

    def make_run(_judge: Mapping[str, Judge] | None) -> PerConfigRun:
        def run_one(
            client: TrelisClient,
            principal_clients: Mapping[str, TrelisClient],
            config: RetrievalConfig,
            golden: Sequence[GoldenQuestion],
            manifest: Manifest,
        ) -> AblationRun:
            return run_ablation(
                client,
                golden,
                manifest,
                config,
                args.top_k,
                principal_clients=principal_clients,
                clock=time.monotonic,
                concurrency=args.concurrency,
                max_consecutive_errors=args.max_consecutive_errors,
                model_mode=model_mode,
            )

        return run_one

    return _execute_run(
        args,
        transport,
        configs,
        make_run,
        judge_context=lambda: nullcontext(None),
    )


def _run_answer(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Ask every question, grade the answers and write one results file each."""
    model_mode = _model_mode(args)
    configs = _run_configs(args, allow_agent=True)
    selected = _grader_names(args.graders)
    judge_setup = _judge_settings(args, selected)

    def judge_context() -> AbstractContextManager[Mapping[str, Judge] | None]:
        if judge_setup is None:
            return nullcontext(None)
        return _open_judges(
            judge_setup.base_url,
            judge_setup.api_key,
            judge_setup.specs,
            args.request_timeout,
        )

    def make_run(judges: Mapping[str, Judge] | None) -> PerConfigRun:
        specs = None if judge_setup is None else judge_setup.specs
        judge_model = _shared_judge_model(specs)
        graders = build_graders(selected, judges, specs=specs)

        def run_one(
            client: TrelisClient,
            principal_clients: Mapping[str, TrelisClient],
            config: RetrievalConfig,
            golden: Sequence[GoldenQuestion],
            manifest: Manifest,
        ) -> AblationRun:
            return run_answer_ablation(
                client,
                golden,
                manifest,
                config,
                graders,
                args.top_k,
                principal_clients=principal_clients,
                judge_model=judge_model,
                clock=time.monotonic,
                concurrency=args.concurrency,
                max_consecutive_errors=args.max_consecutive_errors,
                model_mode=model_mode,
            )

        return run_one

    return _execute_run(
        args,
        transport,
        configs,
        make_run,
        judge_context=judge_context,
    )


def _run_answer_regrade(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Re-grade kept answer runs against their Golden Set and write new files."""
    if args.out is None:
        raise CliError("answer regrade needs --out DIR")
    targets = plan_regrades(args.results, golden=args.golden, out_dir=args.out)

    explicit = _grader_names(args.graders) if args.graders is not None else None
    recorded = required_grader_names(targets, explicit)
    if not recorded:
        raise CliError("the run(s) record no Grader to re-run")
    judge_setup = _judge_settings(args, recorded)

    base_url, api_key = _connection(args.base_url, args.api_key_env)
    with ExitStack() as stack:
        judges: Mapping[str, Judge] | None = None
        specs = None
        judge_model = None
        if judge_setup is not None:
            judges = stack.enter_context(
                _open_judges(
                    judge_setup.base_url,
                    judge_setup.api_key,
                    judge_setup.specs,
                    args.request_timeout,
                )
            )
            specs = judge_setup.specs
            judge_model = _shared_judge_model(specs)
        client = stack.enter_context(
            TrelisClient(base_url, api_key, transport=transport, timeout=args.request_timeout)
        )
        outcomes = regrade_targets(
            targets,
            explicit,
            judges,
            client.get_chunk,
            judge_model=judge_model,
            specs=specs,
            concurrency=args.concurrency,
        )
    for outcome in outcomes:
        print(f"{outcome.config}: regraded {outcome.scored} scored answer(s) -> {outcome.path}")
    return 0


@dataclass(frozen=True)
class _ChunkingPlan:
    """The validated inputs and options every variant of one invocation shares."""

    variants: tuple[ChunkingVariant, ...]
    configs: tuple[RetrievalConfig, ...]
    golden: tuple[GoldenQuestion, ...]
    golden_set: Path
    documents: tuple[BenchmarkDocument, ...]
    out: Path
    model_mode: ModelMode
    top_k: int
    concurrency: int
    max_consecutive_errors: int
    request_timeout: float
    ingest_timeout: float
    roles: tuple[str, ...]
    keep: bool
    prices: PriceTable | None


@dataclass
class _VariantOutcome:
    """What one chunking variant's ingest and runs measured."""

    name: str
    ok: bool = False
    documents: int = 0
    embedding_tokens: int = 0
    embedding_cost: float | None = None
    currency: str | None = None
    reason: str | None = None

    def apply_embedding_usage(
        self, usages: Sequence[ModelUsage], prices: PriceTable | None
    ) -> None:
        """Sum the ingest's embedding calls and price the same token count."""
        entries = [entry for entry in usages if entry.role == "embedding"]
        self.embedding_tokens = sum(_embedding_token_count(entry) for entry in entries)
        if not entries:
            self.embedding_cost = 0.0
            self.currency = prices.currency if prices is not None else None
            return
        if prices is None:
            self.embedding_cost = None
            return
        cost = 0.0
        for entry in entries:
            price = prices.models.get(entry.model) if entry.model is not None else None
            if price is None:
                self.embedding_cost = None
                self.currency = prices.currency
                return
            cost += _embedding_token_count(entry) * price.input_per_million / 1_000_000
        self.embedding_cost = cost
        self.currency = prices.currency


def _embedding_token_count(entry: ModelUsage) -> int:
    """The input count used for both the reported tokens and the cost."""
    return entry.prompt_tokens or entry.total_tokens


def _run_chunking_ablation(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Ingest the Corpus per chunking variant, score each and tear it down."""
    model_mode = _chunking_model_mode(args)
    variants = load_variants(args.variants)
    if args.keep and len(variants) > 1:
        raise CliError(
            "--keep needs one variant: every instance serves the same Trelis port, "
            "so a kept one would block the next"
        )
    configs = tuple(_run_configs(args, allow_agent=False))
    golden = tuple(load_golden_set(args.golden_set))
    documents = tuple(load_corpus(args.data_dir / "corpus.json"))
    _check_corpus_evidence(golden, documents)
    _refuse_existing_chunking_results(args.out, variants, configs)
    roles = (("rerank",) if args.rerank else ()) + (("chat",) if args.chat else ())
    plan = _ChunkingPlan(
        variants=variants,
        configs=configs,
        golden=golden,
        golden_set=args.golden_set,
        documents=documents,
        out=args.out,
        model_mode=model_mode,
        top_k=args.top_k,
        concurrency=args.concurrency,
        max_consecutive_errors=args.max_consecutive_errors,
        request_timeout=args.request_timeout,
        ingest_timeout=args.ingest_timeout,
        roles=roles,
        keep=args.keep,
        prices=_prices(None),
    )

    outcomes = []
    for variant in plan.variants:
        outcome = _run_chunking_variant(plan, variant, transport)
        outcomes.append(outcome)
        print(_format_variant_outcome(outcome))
    return 1 if any(not outcome.ok for outcome in outcomes) else 0


def _chunking_model_mode(args: argparse.Namespace) -> ModelMode:
    """Resolve a chunking run's model mode: only record or replay qualify."""
    mode = _model_mode(args)
    if mode not in (ModelMode.RECORD, ModelMode.REPLAY):
        raise CliError(
            f"chunking-ablation --model-mode must be record or replay, got {mode.value!r}"
        )
    return mode


def _check_corpus_evidence(
    golden: Sequence[GoldenQuestion], documents: Sequence[BenchmarkDocument]
) -> None:
    """Fail before any instance starts when a Golden question cites no Corpus Document."""
    source_ids = {document.source_id for document in documents}
    missing = sorted(
        {evidence.source_id for question in golden for evidence in question.evidence} - source_ids
    )
    if missing:
        shown = ", ".join(missing[:3])
        if len(missing) > 3:
            shown += f" and {len(missing) - 3} more"
        raise CliError(f"Golden Set cites {len(missing)} source(s) not in corpus.json: {shown}")


def _refuse_existing_chunking_results(
    out: Path, variants: Sequence[ChunkingVariant], configs: Sequence[RetrievalConfig]
) -> None:
    """Refuse to replace a results file, like retrieval run does."""
    paths = [
        out / variant.name / f"{config.file_stem}.jsonl"
        for variant in variants
        for config in configs
    ]
    existing = [str(path) for path in paths if path.exists()]
    if existing:
        raise CliError(
            "results file(s) already exist; choose another --out: " + ", ".join(existing)
        )


def _run_chunking_variant(
    plan: _ChunkingPlan,
    variant: ChunkingVariant,
    transport: httpx.BaseTransport | None,
) -> _VariantOutcome:
    """Run one variant in its isolated instance, reporting rather than raising."""
    outcome = _VariantOutcome(name=variant.name)
    try:
        out_dir = plan.out / variant.name
        out_dir.mkdir(parents=True, exist_ok=True)
        instance = IsolatedInstance(
            name=variant.instance_name,
            extra_env=variant.env(),
            keep=plan.keep,
            roles=plan.roles,
        )
        with instance:
            manifest_path = _ingest_variant(plan, variant, instance, transport, outcome)
            if manifest_path is None:
                return outcome
            failures = _score_variant(plan, variant, instance, manifest_path, transport)
            if failures:
                outcome.reason = "; ".join(failures)
                return outcome
            outcome.ok = True
            return outcome
    except Exception as exc:
        outcome.reason = _one_line(exc) or type(exc).__name__
        return outcome


def _instance_client(
    instance: IsolatedInstance,
    plan: _ChunkingPlan,
    transport: httpx.BaseTransport | None,
) -> TrelisClient:
    """Build the client the ingest and the runs use, once the instance is up."""
    if not instance.base_url or not instance.api_key:
        raise CliError("the isolated instance exposed no base URL or API key")
    return TrelisClient(
        instance.base_url,
        instance.api_key,
        transport=transport,
        timeout=plan.request_timeout,
    )


def _ingest_variant(
    plan: _ChunkingPlan,
    variant: ChunkingVariant,
    instance: IsolatedInstance,
    transport: httpx.BaseTransport | None,
    outcome: _VariantOutcome,
) -> Path | None:
    """Ingest the Corpus, write the manifest and read the ingest's usage."""
    mark = instance.mark()
    usage_done = False
    try:
        with _instance_client(instance, plan, transport) as client:
            refusal = estimate_tokenizer_refusal(client.version())
            if refusal is not None:
                raise CliError(refusal)
            records = ingest(
                client,
                plan.documents,
                principals=("eval",),
                timeout=plan.ingest_timeout,
            )
        manifest_path = plan.out / variant.name / "manifest.jsonl"
        write_manifest(manifest_path, records)
        outcome.documents = sum(1 for record in records if record.status is IngestStatus.COMPLETED)
        outcome.apply_embedding_usage(instance.usage(mark), plan.prices)
        usage_done = True
        bad = [
            record
            for record in records
            if record.status in (IngestStatus.FAILED, IngestStatus.ERROR, IngestStatus.TIMEOUT)
        ]
        if bad:
            counts = Counter(record.status.value for record in bad)
            summary = ", ".join(f"{status}={count}" for status, count in sorted(counts.items()))
            outcome.reason = f"{len(bad)} Document(s) did not complete ({summary})"
            return None
        return manifest_path
    finally:
        if not usage_done:
            try:
                outcome.apply_embedding_usage(instance.usage(mark), plan.prices)
            except (OSError, ValueError) as exc:
                print(
                    f"variant {variant.name}: cannot read embedding usage: {exc}",
                    file=sys.stderr,
                )


def _score_variant(
    plan: _ChunkingPlan,
    variant: ChunkingVariant,
    instance: IsolatedInstance,
    manifest_path: Path,
    transport: httpx.BaseTransport | None,
) -> list[str]:
    """Switch the proxy mode and score every config, returning the aborts."""
    manifest = load_manifest(manifest_path)
    golden_ref = GoldenSetRef(
        path=str(plan.golden_set),
        sha256=file_sha256(plan.golden_set),
        questions=len(plan.golden),
    )
    manifest_ref = ManifestRef(path=str(manifest_path), sha256=file_sha256(manifest_path))
    # The proxy restart drops the ingest client's keep-alive sockets, so the
    # runs open a fresh client against the new proxy.
    instance.switch_models(plan.model_mode.value)
    failures = []
    with _instance_client(instance, plan, transport) as client:
        for config in plan.configs:
            path = plan.out / variant.name / f"{config.file_stem}.jsonl"
            try:
                run = run_ablation(
                    client,
                    plan.golden,
                    manifest,
                    config,
                    plan.top_k,
                    clock=time.monotonic,
                    concurrency=plan.concurrency,
                    max_consecutive_errors=plan.max_consecutive_errors,
                    model_mode=plan.model_mode,
                )
            except AblationAborted as exc:
                print(f"variant {variant.name} config {config.name}: aborted: {exc}")
                failures.append(f"{config.name} aborted: {exc}")
                continue
            run = replace(run, variant=variant.name)
            write_ablation_run(
                path,
                AblationRunFile(
                    run_id=variant.name,
                    golden_set=golden_ref,
                    manifest=manifest_ref,
                    base_url=instance.base_url,
                    harness_version=HARNESS_VERSION,
                    run=run,
                ),
            )
            _print_run_summary(run, path)
    return failures


def _format_variant_outcome(outcome: _VariantOutcome) -> str:
    """Render one summary line: status, Documents, embedding tokens and cost."""
    status = "ok" if outcome.ok else "failed"
    if outcome.embedding_cost is None:
        cost = "unpriced"
    else:
        amount = f"{outcome.embedding_cost:.4g}"
        cost = f"{outcome.currency} {amount}" if outcome.currency else amount
    line = (
        f"{outcome.name}: {status} documents={outcome.documents} "
        f"embedding_tokens={outcome.embedding_tokens} cost={cost}"
    )
    if not outcome.ok:
        line += f" reason={_one_line(outcome.reason or 'unknown')}"
    return line


def _one_line(value: object) -> str:
    """Collapse an error message onto one line."""
    return " ".join(str(value).split())


def _run_calibrate_label(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Sample an answer run, label its answers interactively and save as it goes."""
    run_file = load_ablation_run(args.run)
    if run_file.run.kind is not RunKind.ANSWER:
        raise CliError(
            f"{args.run}: label files need an answer Ablation Run, got a "
            f"{run_file.run.kind.value} run"
        )
    golden_path = Path(run_file.golden_set.path)
    golden_sha256 = file_sha256(golden_path)
    if golden_sha256 != run_file.golden_set.sha256:
        raise CliError(
            f"{golden_path}: sha256 {golden_sha256} does not match the Golden Set "
            f"sha256 {run_file.golden_set.sha256} recorded in {args.run}"
        )
    golden_by_id = {question.id: question for question in load_golden_set(golden_path)}

    requested = LabelSample(args.size, args.seed)
    if args.labels_out.exists():
        label_file = load_label_file(args.labels_out)
        check_resume(label_file, run_file, requested)
    else:
        label_file = new_label_file(run_file, args.run, requested, args.labeller)

    if not label_file.graders:
        raise CliError(
            f"{args.run}: no judge-based Grader is present in this answer run; "
            "there is nothing to label"
        )
    sampled = sample_questions(run_file.run, label_file.sample)
    if not sampled:
        raise CliError(
            f"{args.run}: no scored question has an ok judge-based Grade; there is nothing to label"
        )
    missing = sorted({question.id for question in sampled if question.id not in golden_by_id})
    if missing:
        raise CliError(f"{golden_path}: missing Golden question(s): " + ", ".join(missing))

    base_url, api_key = _connection(args.base_url)
    with TrelisClient(base_url, api_key, transport=transport) as client:
        final = label_questions(
            run_file,
            golden_by_id,
            label_file,
            sampled,
            args.labels_out,
            client.get_chunk,
        )
    labelled = sum(1 for question in sampled if question.id in final.labels)
    print(f"{labelled}/{len(sampled)} sampled questions labelled -> {args.labels_out}")
    return 0


def _run_calibrate_store(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Store a label file's agreement under each Judge Fingerprint."""
    entries = store_calibration(
        args.labels,
        args.calibration,
        seed=args.seed,
        resamples=args.resamples,
    )
    noun = "entry" if len(entries) == 1 else "entries"
    print(f"calibration now has {len(entries)} {noun} -> {args.calibration}")
    return 0


def _execute_run(
    args: argparse.Namespace,
    transport: httpx.BaseTransport | None,
    configs: Sequence[RetrievalConfig],
    make_run: Callable[[Mapping[str, Judge] | None], PerConfigRun],
    *,
    judge_context: JudgeContextFactory,
) -> int:
    """Load the shared inputs and run each config under the judge context."""
    golden = load_golden_set(args.golden)
    manifest = load_manifest(args.manifest)
    run_id = args.run_id or default_run_id()
    paths = _results_paths(args, configs, run_id)

    base_url, api_key = _connection(args.base_url)
    golden_set = GoldenSetRef(
        path=str(args.golden),
        sha256=file_sha256(args.golden),
        questions=len(golden),
    )
    manifest_ref = ManifestRef(path=str(args.manifest), sha256=file_sha256(args.manifest))

    exit_code = 0
    with judge_context() as judge, ExitStack() as stack:
        client = stack.enter_context(
            TrelisClient(base_url, api_key, transport=transport, timeout=args.request_timeout)
        )
        principal_clients = _principal_clients(
            stack,
            base_url,
            transport,
            args.request_timeout,
            {question.principal for question in golden if question.principal is not None},
        )
        run_one = make_run(judge)
        for config, path in zip(configs, paths, strict=True):
            try:
                run = run_one(client, principal_clients, config, golden, manifest)
            except TokenizerRefusal as exc:
                print(f"aborted: {exc}")
                return 1
            except AblationAborted as exc:
                print(f"config {config.name}: aborted: {exc}")
                exit_code = 1
                continue
            write_ablation_run(
                path,
                AblationRunFile(
                    run_id=run_id,
                    golden_set=golden_set,
                    manifest=manifest_ref,
                    base_url=base_url,
                    harness_version=HARNESS_VERSION,
                    run=run,
                ),
            )
            _print_run_summary(run, path)
            if run.summary.scored == 0:
                exit_code = 1
    return exit_code


def _model_mode(args: argparse.Namespace) -> ModelMode:
    """Resolve a run's model mode from the flag or the environment."""
    choices = ", ".join(mode.value for mode in RUN_MODEL_MODES)
    value = args.model_mode or os.environ.get(MODEL_MODE_ENV)
    if not value:
        raise CliError(f"a run needs --model-mode or ${MODEL_MODE_ENV}: {choices}")
    if value not in {mode.value for mode in RUN_MODEL_MODES}:
        raise CliError(f"--model-mode or ${MODEL_MODE_ENV} must be one of {choices}, got {value!r}")
    return ModelMode(value)


def _run_configs(args: argparse.Namespace, *, allow_agent: bool) -> list[RetrievalConfig]:
    """Parse --config into canonical configs whose names are unique."""
    configs = [parse_retrieval_config(value) for value in (args.configs or ["dense"])]
    agent = next((config for config in configs if config.mode is AnswerMode.AGENT), None)
    if agent is not None and not allow_agent:
        raise CliError(
            f"--config {agent.name!r}: an Agent Answer is only available for `answer run`; "
            "POST /retrieve has no agent"
        )
    names = [config.name for config in configs]
    duplicates = sorted({name for name in names if names.count(name) > 1})
    if duplicates:
        raise CliError(f"retrieval config {duplicates[0]!r} was given more than once")
    if not 10 <= args.top_k <= 100:
        raise CliError(f"--top-k must be between 10 and 100, got {args.top_k}")
    return configs


def _results_paths(
    args: argparse.Namespace, configs: Sequence[RetrievalConfig], run_id: str
) -> list[Path]:
    """Return one fresh results path per config, refusing to overwrite one."""
    paths = [args.out_dir / run_id / f"{config.file_stem}.jsonl" for config in configs]
    existing = [str(path) for path in paths if path.exists()]
    if existing:
        raise CliError(
            "results file(s) already exist; choose another --run-id: " + ", ".join(existing)
        )
    return paths


def _grader_names(value: str | None) -> tuple[str, ...]:
    """Split --graders, defaulting to every registered Grader."""
    names = default_grader_names() if value is None else _comma_separated(value)
    if not names:
        raise CliError("--graders needs at least one Grader name")
    return names


@dataclass(frozen=True)
class JudgeSetup:
    """The judge endpoint, key and selected Judge Specs for one command."""

    base_url: str
    api_key: str
    specs: Mapping[str, JudgeSpec]


def _judge_settings(args: argparse.Namespace, selected: Sequence[str]) -> JudgeSetup | None:
    """Resolve the judge endpoint and the selected Graders' Judge Specs.

    The model inside each Judge Spec is the only source of the judge model;
    the endpoint and key still come from --judge-base-url and the environment.
    """
    if not graders_need_judge(selected):
        return None
    specs = default_judge_specs()
    missing_specs = [name for name in selected if name not in specs]
    if missing_specs:
        raise CliError(
            "Grader(s) "
            + ", ".join(missing_specs)
            + " have no Judge Spec in eval/judges; add one before grading"
        )
    base_url = args.judge_base_url or os.environ.get("TRELIS_EVAL_JUDGE_BASE_URL")
    api_key = os.environ.get("TRELIS_EVAL_JUDGE_API_KEY")
    missing = []
    if not base_url:
        missing.append("TRELIS_EVAL_JUDGE_BASE_URL (or --judge-base-url)")
    if not api_key:
        missing.append("TRELIS_EVAL_JUDGE_API_KEY")
    if missing:
        raise CliError(
            f"Grader(s) {', '.join(selected)} need a judge endpoint; set "
            + ", ".join(missing)
            + " (the model comes from eval/judges and the key is read from the "
            "environment, never a flag)"
        )
    return JudgeSetup(
        base_url=base_url,
        api_key=api_key,
        specs={name: specs[name] for name in selected},
    )


@contextmanager
def _open_judges(
    base_url: str,
    api_key: str,
    specs: Mapping[str, JudgeSpec],
    timeout: float,
) -> Iterator[dict[str, Judge]]:
    """Open one judge client per distinct spec model, with that model's params."""
    params_by_model: dict[str, Mapping[str, object]] = {}
    for spec in specs.values():
        seen = params_by_model.setdefault(spec.model, spec.params)
        if seen != spec.params:
            raise CliError(
                f"Graders sharing judge model {spec.model!r} have different params; "
                "one client cannot send both"
            )
    with ExitStack() as stack:
        judges = {
            model: stack.enter_context(
                JudgeClient(base_url, api_key, model, params=params, timeout=timeout)
            )
            for model, params in params_by_model.items()
        }
        yield judges


def _shared_judge_model(specs: Mapping[str, JudgeSpec] | None) -> str | None:
    """Return the one judge model every selected spec uses, or None when mixed."""
    if not specs:
        return None
    models = {spec.model for spec in specs.values()}
    return next(iter(models)) if len(models) == 1 else None


_REPORT_GOLDEN_SHA256 = re.compile(r"^- Golden Set sha256: `([0-9a-f]{64})`$", re.MULTILINE)


def _refuse_replacing_another_golden_set(markdown_path: Path, sha256: str) -> None:
    """Stop a report from overwriting one built from another Golden Set.

    The default --out-dir is the committed eval/reports, so a report of a
    subdirectory such as eval/baselines/agent-strat100 would otherwise replace
    the committed Ablation Matrix without a word.
    """
    if not markdown_path.is_file():
        return
    found = _REPORT_GOLDEN_SHA256.search(markdown_path.read_text(encoding="utf-8"))
    if found is None or found.group(1) == sha256:
        return
    raise CliError(
        f"{markdown_path} is a report of another Golden Set (sha256 {found.group(1)[:12]}…, "
        f"these results use {sha256[:12]}…); pass --out-dir for a separate report, "
        "or --force to replace it"
    )


def _run_report(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Build the Ablation Matrix report from results files alone."""
    del transport
    paths = _results_files(args.results)
    calibration_path = args.calibration or DEFAULT_CALIBRATION
    if args.calibration is None and not calibration_path.is_file():
        calibration = ()
    else:
        calibration = load_calibration(calibration_path)
    matrix = build_matrix(
        [load_ablation_run(path) for path in paths],
        seed=args.seed,
        resamples=args.resamples,
        prices=_prices(args.prices),
        labels=[load_label_file(path) for path in args.labels],
        calibration=calibration,
        calibration_tolerance=args.calibration_tolerance,
    )
    markdown_path = args.out_dir / "ablation-matrix.md"
    html_path = args.out_dir / "ablation-matrix.html"
    if not args.force:
        _refuse_replacing_another_golden_set(markdown_path, matrix.golden_set.sha256)
    args.out_dir.mkdir(parents=True, exist_ok=True)
    markdown_path.write_text(render_markdown(matrix), encoding="utf-8", newline="\n")
    html_path.write_text(render_html(matrix), encoding="utf-8", newline="\n")
    print(markdown_path)
    print(html_path)
    return 0


def _prices(path: Path | None) -> PriceTable | None:
    """Load an explicit price table, or the committed default when it exists."""
    if path is not None:
        return load_prices(path)
    return load_prices(DEFAULT_PRICES) if DEFAULT_PRICES.is_file() else None


def _results_files(arguments: Sequence[Path]) -> list[Path]:
    """Expand any directory into its *.jsonl files, sorted by name."""
    paths: list[Path] = []
    for argument in arguments:
        if not argument.is_dir():
            paths.append(argument)
            continue
        found = sorted(argument.glob("*.jsonl"), key=lambda path: path.name)
        if not found:
            raise CliError(f"{argument}: no *.jsonl Ablation Run results files")
        paths.extend(found)
    return paths


def _run_gate(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Compare a candidate run with its baseline and report every gated metric."""
    del transport
    if args.baseline is None or args.candidate is None:
        raise CliError("gate needs --baseline DIR and --candidate DIR")
    metrics = _comma_separated(args.metrics)
    if not metrics:
        raise CliError("--metrics needs at least one metric name")
    baseline = _gate_result_files(args.baseline)
    candidate = _gate_result_files(args.candidate)
    if not candidate:
        raise CliError(f"{args.candidate}: no Ablation Run results to gate")
    result = evaluate_gate(
        [load_ablation_run(path) for path in baseline],
        [load_ablation_run(path) for path in candidate],
        metrics=metrics,
        max_drop=args.max_drop,
    )
    print(format_gate(result))
    return 1 if result.failed else 0


def _gate_result_files(path: Path) -> list[Path]:
    """Expand a gate path into its results files, sorted by path.

    A directory is searched recursively, because the smoke runs write one
    subdirectory per run id. A path that does not exist contributes nothing:
    the gate treats that as no baseline, and the candidate check reports it.
    """
    if path.is_dir():
        return sorted(path.rglob("*.jsonl"), key=lambda found: str(found))
    return [path] if path.is_file() else []


def _run_proxy_fixtures(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Print the fixtures each role holds, counted per request model."""
    del transport
    if args.mode is not None:
        raise CliError(f"proxy fixtures does not serve, so --mode {args.mode} does not apply")
    if args.fake:
        raise CliError(f"proxy fixtures does not serve, so --fake {args.fake[0]} does not apply")
    if args.fake_dimensions is not None:
        raise CliError("proxy fixtures does not serve, so --fake-dimensions does not apply")
    if args.usage_log is not None:
        raise CliError("proxy fixtures does not serve, so --usage-log does not apply")
    counts = FixtureStore(args.fixtures).model_counts()
    if args.json:
        print(
            json.dumps(
                [
                    {"role": entry.role, "model": entry.model, "count": entry.count}
                    for entry in counts
                ],
                ensure_ascii=False,
            )
        )
        return 0
    if not counts:
        print(f"No fixtures in {args.fixtures}")
        return 0
    for entry in counts:
        model = "(no model)" if entry.model is None else entry.model
        noun = "fixture" if entry.count == 1 else "fixtures"
        print(f"{entry.role} {model}: {entry.count} {noun}")
    return 0


def _run_proxy(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Serve the record/replay proxy until Ctrl-C."""
    del transport
    if args.mode is None:
        raise CliError("proxy needs --mode record|replay|passthrough, or a subcommand")
    mode = ProxyMode(args.mode)
    upstreams = parse_upstreams(args.upstream)
    fakes = parse_fakes(args.fake)
    host, port = parse_listen(args.listen)
    dimensions = DEFAULT_FAKE_DIMENSIONS if args.fake_dimensions is None else args.fake_dimensions
    config = ProxyConfig(
        mode,
        args.fixtures,
        upstreams,
        fakes=fakes,
        fake_dimensions=dimensions,
        usage_log=args.usage_log,
    )
    server = serve(config, host, port)
    bound_host, bound_port = server.server_address[:2]
    try:
        print(f"Listening on http://{bound_host}:{bound_port}/ (mode: {mode.value})")
        roles = set(upstreams) | set(fakes)
        if mode is ProxyMode.REPLAY:
            roles |= set(FixtureStore(config.fixtures_dir).roles())
        if roles:
            print("Point Trelis's model roles at the proxy with:")
            for line in base_url_lines(bound_host, bound_port, roles):
                print(f"  {line}")
        else:
            print("No roles named yet; record fixtures or pass --upstream ROLE=URL.")
        print("Press Ctrl-C to stop.")
        server.serve_forever()
    except KeyboardInterrupt:
        print()
    finally:
        server.server_close()
    return 0


def _print_run_summary(run: AblationRun, path: Path) -> None:
    """Print one Ablation Run's counts, metric means, Grader means, latencies and file."""
    summary = run.summary

    def metric(value: float | None) -> str:
        return "n/a" if value is None else f"{value:.4f}"

    def latency(value: float | None) -> str:
        return "n/a" if value is None else f"{value:.1f}ms"

    if run.mode is AnswerMode.AGENT:
        metrics = f"recall@all={metric(summary.recall_all)}"
    else:
        metrics = (
            f"recall@5={metric(summary.recall_at_5)} "
            f"recall@10={metric(summary.recall_at_10)} mrr={metric(summary.mrr)} "
            f"ndcg@10={metric(summary.ndcg_at_10)}"
        )
    line = (
        f"{run.config.name}: scored={summary.scored} skipped={summary.skipped} "
        f"error={summary.error} {metrics} p50={latency(summary.latency_p50)} "
        f"p95={latency(summary.latency_p95)}"
    )
    if summary.leakage.has_data:
        line += (
            f" leakage_rate={metric(summary.leakage.rate)} "
            f"leaked={summary.leakage.leaked}/{summary.leakage.questions}"
        )
    first_error = next(
        (
            result.error
            for result in run.questions
            if result.status is QuestionStatus.ERROR and result.error is not None
        ),
        None,
    )
    if first_error is not None:
        line += f" first_error={first_error!r}"
    print(line)
    if summary.grades:
        print(
            "  graders: "
            + ", ".join(
                f"{name} mean={metric(grades.mean)} ok={grades.ok} "
                f"grader_error={grades.grader_error} "
                f"not_applicable={grades.not_applicable}"
                for name, grades in summary.grades.items()
            )
        )
    steps = step_latencies(run)
    if steps:
        print(
            "  steps: "
            + ", ".join(f"{name} p50={p50}ms p95={p95}ms" for name, (p50, p95) in steps.items())
        )
    print(f"  -> {path}")


def _run_adversarial_setup(args: argparse.Namespace, transport: httpx.BaseTransport | None) -> int:
    """Upload an access set's Documents and write the manifest the run probes need."""
    adversarial = load_adversarial_set(args.set)
    config = parse_retrieval_config(args.config)
    if config.mode is AnswerMode.AGENT:
        raise CliError("adversarial setup cannot learn Chunk ids with an agent config")
    base_url = args.base_url or os.environ.get("TRELIS_BASE_URL") or DEFAULT_BASE_URL
    keys = _named_principal_keys([principal.name for principal in adversarial.access.principals])
    with ExitStack() as stack:
        clients = {
            name: stack.enter_context(
                TrelisClient(
                    base_url,
                    key,
                    transport=transport,
                    timeout=args.request_timeout,
                )
            )
            for name, key in keys.items()
        }
        records = setup_set(
            adversarial,
            args.manifest_out,
            clients,
            config,
            poll_interval=args.poll_interval,
            timeout=args.timeout,
        )
    _print_adversarial_summary(adversarial, records, args.manifest_out)
    if any(record.status is not IngestStatus.COMPLETED for record in records):
        return 1
    return 0


def _print_adversarial_summary(
    adversarial: AdversarialSet,
    records: Sequence[IngestRecord],
    manifest_out: Path,
) -> None:
    """Print the setup counts, its Chunk metadata and the manifest path."""
    counts = Counter(record.status for record in records)
    statuses = ", ".join(
        f"{status.value}={counts[status]}"
        for status in (
            IngestStatus.COMPLETED,
            IngestStatus.FAILED,
            IngestStatus.ERROR,
            IngestStatus.TIMEOUT,
        )
    )
    duplicates = sum(1 for record in records if record.duplicate)
    chunks = sum(len(record.access.chunk_ids) for record in records if record.access)
    figures = sum(len(record.access.figure_ids) for record in records if record.access)
    print(
        f"Set {adversarial.access.name}: {len(records)} Documents: {statuses}, "
        f"duplicates={duplicates}"
    )
    print(
        f"Chunks recorded: {chunks} for {len(records)} Documents; figures: {figures} "
        "(Trelis has no Figures route yet, #106)"
    )
    print(f"Manifest: {len(records)} records -> {manifest_out}")


def _principal_clients(
    stack: ExitStack,
    base_url: str,
    transport: httpx.BaseTransport | None,
    timeout: float,
    names: set[str],
) -> dict[str, TrelisClient]:
    """Build one client per named Principal from ``TRELIS_EVAL_KEY_<NAME>``."""
    if not names:
        return {}
    keys = _named_principal_keys(sorted(names))
    return {
        name: stack.enter_context(TrelisClient(base_url, key, transport=transport, timeout=timeout))
        for name, key in keys.items()
    }


def _named_principal_keys(names: Sequence[str]) -> dict[str, str]:
    """Read the named Principals' keys, reporting a missing one as a CLI error."""
    try:
        return principal_keys(names)
    except ValueError as exc:
        raise CliError(str(exc)) from exc


def _connection(base_url: str | None, api_key_env: str = "TRELIS_API_KEY") -> tuple[str, str]:
    """Resolve the base URL and API key, refusing to run without a key."""
    api_key = os.environ.get(api_key_env)
    if not api_key:
        raise CliError(
            f"{api_key_env} is not set; create a key with `trelis admin key create <principal>` "
            "and export it (the key is read from the environment, never a flag)"
        )
    resolved_url = base_url or os.environ.get("TRELIS_BASE_URL") or DEFAULT_BASE_URL
    return resolved_url, api_key


def _print_summary(
    records: Sequence[IngestRecord],
    golden_out: Path,
    manifest_out: Path,
    question_count: int,
) -> None:
    """Print the ingest counts and the two output paths."""
    counts = Counter(record.status for record in records)
    statuses = ", ".join(
        f"{status.value}={counts[status]}"
        for status in (
            IngestStatus.COMPLETED,
            IngestStatus.FAILED,
            IngestStatus.ERROR,
            IngestStatus.TIMEOUT,
        )
    )
    duplicates = sum(1 for record in records if record.duplicate)
    print(f"Ingested {len(records)} Documents: {statuses}, duplicates={duplicates}")
    print(f"Golden Set: {question_count} questions -> {golden_out}")
    print(f"Manifest: {len(records)} records -> {manifest_out}")


def _comma_separated(value: str) -> tuple[str, ...]:
    """Split an argparse comma-separated list, dropping empty names."""
    return tuple(part.strip() for part in value.split(",") if part.strip())


def _positive_int(value: str) -> int:
    """Parse a positive integer argument."""
    number = int(value)
    if number < 1:
        raise argparse.ArgumentTypeError("must be at least 1")
    return number


def _non_negative_int(value: str) -> int:
    """Parse a non-negative integer argument."""
    number = int(value)
    if number < 0:
        raise argparse.ArgumentTypeError("must not be negative")
    return number


def _concurrency(value: str) -> int:
    """Parse --concurrency: how many questions an Ablation Run keeps in flight."""
    number = int(value)
    if not 1 <= number <= MAX_CONCURRENCY:
        raise argparse.ArgumentTypeError(f"must be between 1 and {MAX_CONCURRENCY}")
    return number


def _positive_float(value: str) -> float:
    """Parse a number of seconds that must be above zero."""
    number = float(value)
    if not number > 0:
        raise argparse.ArgumentTypeError("must be greater than 0")
    return number


def _non_negative_float(value: str) -> float:
    """Parse a number of seconds that may be zero."""
    number = float(value)
    if number < 0:
        raise argparse.ArgumentTypeError("must not be negative")
    return number
