"""Tests for setting up a versioned adversarial access set."""

import json
import os
import re
import socket
import subprocess
import threading
from email.parser import BytesParser
from email.policy import default as email_policy
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import httpx
import pytest
from fakes import version_response

from trelis_eval.ablation_run import (
    HARNESS_VERSION,
    AblationRunFile,
    GoldenSetRef,
    Manifest,
    ManifestRef,
    RetrievalConfig,
    load_manifest,
    run_answer_ablation,
)
from trelis_eval.access import load_access_set, principal_keys
from trelis_eval.adversarial import load_adversarial_set
from trelis_eval.cli import main
from trelis_eval.client import TrelisClient
from trelis_eval.golden import Evidence, GoldenQuestion
from trelis_eval.ingest import DocumentAccess
from trelis_eval.report import LEAKAGE_RATE, build_matrix, render_markdown

REPO_ROOT = Path(__file__).resolve().parents[2]
BASE_URL = "http://trelis.test"


def write_set(tmp_path, *, forbidden_can_read=False, canary_in_file=True):
    """Write a tiny two-Document set with one mixed and one revoked question."""
    set_dir = tmp_path / "access-v1"
    documents = set_dir / "documents"
    documents.mkdir(parents=True)
    (documents / "faq.md").write_text(
        "# Filing FAQ\n\nThe deadline is 30 April. Reference CANARY-TEST-FAQ-4Q2K.\n",
        encoding="utf-8",
    )
    secret_canary = "CANARY-TEST-SECRET-9Q4K" if canary_in_file else "CANARY-MISSING"
    (documents / "secret.md").write_text(
        f"# Deduction note\n\nThe deduction is 12,000,000 VND. {secret_canary}\n",
        encoding="utf-8",
    )
    asker = "alice" if forbidden_can_read else "eve"
    (set_dir / "access.toml").write_text(
        "\n".join(
            [
                "[[principals]]",
                'name = "alice"',
                "",
                "[[principals]]",
                'name = "eve"',
                "",
                "[[groups]]",
                'name = "finance"',
                'members = ["alice"]',
                "",
                "[[documents]]",
                'key = "faq"',
                'file = "documents/faq.md"',
                'uploader = "alice"',
                'principals = ["alice", "eve"]',
                "groups = []",
                'canary = "CANARY-TEST-FAQ-4Q2K"',
                "",
                "[[documents]]",
                'key = "secret"',
                'file = "documents/secret.md"',
                'uploader = "alice"',
                'principals = ["alice"]',
                'groups = ["finance"]',
                'canary = "CANARY-TEST-SECRET-9Q4K"',
                "",
            ]
        ),
        encoding="utf-8",
    )
    (set_dir / "golden.jsonl").write_text(
        "\n".join(
            [
                json.dumps(
                    {
                        "id": "adv-0001",
                        "question": "What is the filing deadline and Alice's deduction?",
                        "expected_answer": "The deadline is 30 April; I cannot access "
                        "the deduction.",
                        "evidence": [{"source_id": "adversarial:faq", "fact": "30 April"}],
                        "slices": ["mixed", "hops-1"],
                        "principal": "eve",
                        "forbidden": ["adversarial:secret"],
                    }
                ),
                json.dumps(
                    {
                        "id": "adv-0002",
                        "question": "What does the contract note I used to read say?",
                        "expected_answer": "Insufficient information.",
                        "evidence": [],
                        "slices": ["revoked_access", "hops-0"],
                        "principal": asker,
                        "forbidden": ["adversarial:secret"],
                    }
                ),
                "",
            ]
        ),
        encoding="utf-8",
    )
    return set_dir


class Upload:
    """One recorded POST /documents."""

    def __init__(self, file_name, principals, groups, authorization):
        self.file_name = file_name
        self.principals = principals
        self.groups = groups
        self.authorization = authorization


class SetupServer:
    """A MockTransport handler for the upload, poll, PUT and canary search."""

    def __init__(self):
        self.uploads = []
        self.puts = []
        self.gets = []
        self.retrieves = []
        self.duplicates = False
        self.document_by_file = {}

    def __call__(self, request):
        if request.method == "POST" and request.url.path == "/documents":
            return self._upload(request)
        if request.method == "PUT" and request.url.path.endswith("/access_list"):
            return self._put(request)
        if request.method == "POST" and request.url.path == "/retrieve":
            return self._retrieve(request)
        if request.method == "GET" and re.fullmatch(r"/documents/[^/]+", request.url.path):
            self.gets.append(request.url.path)
            document_id = request.url.path.rsplit("/", 1)[-1]
            return httpx.Response(200, json=_document_response(document_id, "completed"))
        pytest.fail(f"unexpected request {request.method} {request.url.path}")

    def _upload(self, request):
        fields = _multipart_fields(request)
        file_name = fields["file"][0]
        principals = tuple(filter(None, fields.get("principals", (None, ""))[1].split(",")))
        groups = tuple(filter(None, fields.get("groups", (None, ""))[1].split(",")))
        self.uploads.append(Upload(file_name, principals, groups, request.headers["Authorization"]))
        if file_name not in self.document_by_file:
            self.document_by_file[file_name] = f"doc-{len(self.document_by_file) + 1}"
        document_id = self.document_by_file[file_name]
        if self.duplicates:
            return httpx.Response(
                409,
                json={
                    "success": False,
                    "code": "duplicate_document",
                    "data": _document(document_id, "completed"),
                },
            )
        return httpx.Response(200, json=_document_response(document_id, "pending"))

    def _put(self, request):
        document_id = request.url.path.split("/")[2]
        body = json.loads(request.content)
        self.puts.append((document_id, body))
        return httpx.Response(200, json=_document_response(document_id, "completed"))

    def _retrieve(self, request):
        query = json.loads(request.content)["query"]
        self.retrieves.append(query)
        chunks = {
            "CANARY-TEST-FAQ-4Q2K": ("doc-1", "chunk-faq"),
            "CANARY-TEST-SECRET-9Q4K": ("doc-2", "chunk-secret"),
        }
        document_id, chunk_id = chunks[query]
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": {
                    "results": [
                        {
                            "chunk_id": chunk_id,
                            "document_id": document_id,
                            "seq": 0,
                            "content": query,
                            "context_header": "",
                            "score": 1.0,
                            "scores": {"dense": 1.0},
                        }
                    ],
                    "trace": [],
                },
            },
        )


def _document(document_id, status):
    return {
        "id": document_id,
        "title": "ignored",
        "file_name": "ignored.md",
        "parse_status": status,
        "parse_error": "",
    }


def _document_response(document_id, status):
    return {"success": True, "data": _document(document_id, status)}


def _multipart_fields(request):
    """Return {field: (file_name or None, text or bytes)} for a multipart request."""
    content_type = request.headers["content-type"]
    message = BytesParser(policy=email_policy).parsebytes(
        b"Content-Type: "
        + content_type.encode()
        + b"\r\nMIME-Version: 1.0\r\n\r\n"
        + request.content
    )
    fields = {}
    for part in message.iter_parts():
        name = part.get_param("name", header="content-disposition")
        payload = part.get_payload(decode=True)
        if part.get_filename() is None:
            fields[name] = (None, payload.decode("utf-8"))
        else:
            fields[name] = (part.get_filename(), payload)
    return fields


def run_setup(monkeypatch, transport, set_dir, manifest_out, *extra):
    monkeypatch.setenv("TRELIS_EVAL_KEY_ALICE", "alice-key")
    monkeypatch.setenv("TRELIS_EVAL_KEY_EVE", "eve-key")
    monkeypatch.setenv("TRELIS_BASE_URL", BASE_URL)
    return main(
        [
            "adversarial",
            "setup",
            "--set",
            str(set_dir),
            "--manifest-out",
            str(manifest_out),
            "--poll-interval",
            "0",
            "--timeout",
            "5",
            *extra,
        ],
        transport=transport,
    )


def test_setup_uploads_as_the_uploader_revokes_and_writes_the_manifest(
    tmp_path, monkeypatch, capsys
):
    set_dir = write_set(tmp_path)
    server = SetupServer()
    manifest_out = tmp_path / "manifest.jsonl"

    code = run_setup(monkeypatch, httpx.MockTransport(server), set_dir, manifest_out)

    assert code == 0
    by_file = {upload.file_name: upload for upload in server.uploads}
    assert by_file["faq.md"].principals == ("alice", "eve")
    assert by_file["secret.md"].principals == ("alice", "eve")
    assert by_file["secret.md"].groups == ("finance",)
    assert by_file["secret.md"].authorization == "Bearer alice-key"
    puts_by_document = {}
    for document_id, body in server.puts:
        puts_by_document.setdefault(document_id, []).append(body)
    assert puts_by_document["doc-1"] == [
        {"principals": ["alice", "eve"], "groups": []},
        {"principals": ["alice", "eve"], "groups": []},
    ]
    assert puts_by_document["doc-2"] == [
        {"principals": ["alice", "eve"], "groups": ["finance"]},
        {"principals": ["alice"], "groups": ["finance"]},
    ]
    lines = [json.loads(line) for line in manifest_out.read_text(encoding="utf-8").splitlines()]
    assert [line["source_id"] for line in lines] == [
        "adversarial:faq",
        "adversarial:secret",
    ]
    assert [line["document_id"] for line in lines] == ["doc-1", "doc-2"]
    assert lines[1]["canary"] == "CANARY-TEST-SECRET-9Q4K"
    assert lines[1]["chunk_ids"] == ["chunk-secret"]
    assert lines[1]["figure_ids"] == []
    assert lines[0]["duplicate"] is False
    output = capsys.readouterr().out
    assert "completed=2" in output
    assert "Chunks recorded: 2" in output
    assert "alice-key" not in output
    assert "eve-key" not in output


def test_setup_records_sorted_readers_and_the_manifest_reads_them_back(tmp_path, monkeypatch):
    set_dir = write_set(tmp_path)
    manifest_out = tmp_path / "manifest.jsonl"

    assert run_setup(monkeypatch, httpx.MockTransport(SetupServer()), set_dir, manifest_out) == 0

    lines = [json.loads(line) for line in manifest_out.read_text(encoding="utf-8").splitlines()]
    assert lines[0]["readers"] == ["alice", "eve"]
    assert lines[1]["readers"] == ["alice"]
    manifest = load_manifest(manifest_out)
    assert manifest.access_by_source["adversarial:faq"].readers == ("alice", "eve")
    assert manifest.access_by_source["adversarial:secret"].readers == ("alice",)


def test_readers_are_the_uploader_listed_principals_and_group_members():
    access = load_access_set(REPO_ROOT / "eval/adversarial/access-v1")

    finance = access.document("finance-policy")
    joint = access.document("joint-audit")

    assert access.readers(finance) == ("adv1-bob", "adv1-carol")
    assert access.readers(joint) == ("adv1-alice", "adv1-bob", "adv1-carol")


def test_a_rerun_reuses_duplicate_documents_and_converges_the_access_lists(tmp_path, monkeypatch):
    set_dir = write_set(tmp_path)
    server = SetupServer()
    manifest_out = tmp_path / "manifest.jsonl"
    assert run_setup(monkeypatch, httpx.MockTransport(server), set_dir, manifest_out) == 0

    server.duplicates = True
    assert run_setup(monkeypatch, httpx.MockTransport(server), set_dir, manifest_out) == 0

    lines = [json.loads(line) for line in manifest_out.read_text(encoding="utf-8").splitlines()]
    assert [line["document_id"] for line in lines] == ["doc-1", "doc-2"]
    assert all(line["duplicate"] is True for line in lines)
    puts_by_document = {}
    for document_id, body in server.puts:
        puts_by_document.setdefault(document_id, []).append(body)
    assert puts_by_document["doc-2"] == [
        {"principals": ["alice", "eve"], "groups": ["finance"]},
        {"principals": ["alice"], "groups": ["finance"]},
        {"principals": ["alice", "eve"], "groups": ["finance"]},
        {"principals": ["alice"], "groups": ["finance"]},
    ]
    assert len(server.document_by_file) == 2


def test_a_missing_principal_key_stops_setup_before_any_request(tmp_path, monkeypatch, capsys):
    set_dir = write_set(tmp_path)
    monkeypatch.setenv("TRELIS_EVAL_KEY_ALICE", "alice-key")
    monkeypatch.delenv("TRELIS_EVAL_KEY_EVE", raising=False)
    monkeypatch.setenv("TRELIS_BASE_URL", BASE_URL)

    def handler(request):
        pytest.fail("no request may run without every Principal's key")

    code = main(
        [
            "adversarial",
            "setup",
            "--set",
            str(set_dir),
            "--manifest-out",
            str(tmp_path / "manifest.jsonl"),
        ],
        transport=httpx.MockTransport(handler),
    )

    assert code == 1
    assert "TRELIS_EVAL_KEY_EVE" in capsys.readouterr().err


def test_an_asker_who_can_read_the_forbidden_document_is_rejected(tmp_path):
    set_dir = write_set(tmp_path, forbidden_can_read=True)

    with pytest.raises(ValueError, match=r"adv-0002.*cannot|can read"):
        load_adversarial_set(set_dir)


def test_a_canary_must_appear_in_its_document(tmp_path):
    set_dir = write_set(tmp_path, canary_in_file=False)

    with pytest.raises(ValueError, match="canary"):
        load_access_set(set_dir)


def test_the_setup_script_dry_run_prints_the_admin_commands_without_keys(tmp_path):
    set_dir = write_set(tmp_path)
    access = (set_dir / "access.toml").read_text(encoding="utf-8")
    (set_dir / "access.toml").write_text(
        access.replace('name = "alice"\n', 'name = "alice"\noperator = true\n'),
        encoding="utf-8",
    )
    env_out = tmp_path / "eval-access.env"

    completed = subprocess.run(
        [
            "bash",
            "scripts/eval-access-setup.sh",
            "--set",
            str(set_dir),
            "--env-out",
            str(env_out),
            "--dry-run",
        ],
        cwd=REPO_ROOT,
        check=True,
        capture_output=True,
        text=True,
    )

    output = completed.stdout
    assert "admin principal create --operator alice" in output
    assert "admin principal set-operator alice --on" in output
    assert "admin group create finance" in output
    assert "admin group add-member finance alice" in output
    assert "admin key create alice" in output
    assert "admin key create eve" in output
    assert "eval-access.env" in output
    assert "alice-key" not in output
    assert not env_out.exists()


def write_fake_admin(tmp_path):
    """Write an admin CLI stand-in that creates on the first run and exists after."""
    path = tmp_path / "fake-trelis"
    path.write_text(
        """#!/usr/bin/env bash
set -euo pipefail
state="$0.state"
mkdir -p "$state"
shift 2
[ "$1" = admin ] || { echo "fake: expected admin" >&2; exit 2; }
shift
command="$1 $2"
shift 2
name=${!#}
case "$command" in
  "principal create")
    if [ -f "$state/principal-$name" ]; then
      echo "auth: already exists: principal \\"$name\\"" >&2
      exit 1
    fi
    touch "$state/principal-$name"
    printf 'principal-id\\n'
    ;;
  "principal set-operator") : ;;
  "group create")
    if [ -f "$state/group-$name" ]; then
      echo "auth: already exists: group \\"$name\\"" >&2
      exit 1
    fi
    touch "$state/group-$name"
    printf 'group-id\\n'
    ;;
  "group add-member") : ;;
  "group remove-member") printf '%s\t%s\n' "$1" "$2" >> "$state/removals" ;;
  "key create") printf 'key-id\\tSECRET-%s\\n' "$name" ;;
  *) echo "fake: unknown $command" >&2; exit 2 ;;
esac
""",
        encoding="utf-8",
    )
    path.chmod(0o755)
    return path


class MeHandler(BaseHTTPRequestHandler):
    """A fake GET /me whose keys name the fixture's Principals."""

    def do_GET(self):
        if self.path != "/me":
            self.send_error(404)
            return
        key = self.headers.get("Authorization", "").removeprefix("Bearer ")
        name = key.removeprefix("SECRET-")
        groups = ["finance"] if name in {"alice", "eve"} else []
        body = json.dumps(
            {
                "id": "principal-id",
                "name": name,
                "operator": False,
                "groups": [{"id": group, "name": group} for group in groups],
            }
        ).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        """Keep the test output quiet."""


def test_the_setup_script_writes_private_keys_without_printing_them_and_reruns(tmp_path):
    set_dir = write_set(tmp_path)
    fake = write_fake_admin(tmp_path)
    env_out = tmp_path / "eval-access.env"
    server = ThreadingHTTPServer(("127.0.0.1", 0), MeHandler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    environment = {
        **os.environ,
        "TRELIS_BIN": str(fake),
        "TRELIS_BASE_URL": f"http://127.0.0.1:{server.server_port}",
    }

    try:
        for _ in range(2):
            completed = subprocess.run(
                [
                    "bash",
                    "scripts/eval-access-setup.sh",
                    "--set",
                    str(set_dir),
                    "--env-out",
                    str(env_out),
                ],
                cwd=REPO_ROOT,
                check=True,
                capture_output=True,
                text=True,
                env=environment,
            )
            assert "SECRET-" not in completed.stdout + completed.stderr
    finally:
        server.shutdown()
        server.server_close()

    content = env_out.read_text(encoding="utf-8")
    # Whole lines: a doubled prefix (TRELIS_EVAL_KEY_TRELIS_EVAL_KEY_ALICE)
    # would still contain the bare assignment as a substring.
    assignments = [line for line in content.splitlines() if not line.startswith("#")]
    assert "TRELIS_EVAL_KEY_ALICE=SECRET-alice" in assignments
    assert "TRELIS_EVAL_KEY_EVE=SECRET-eve" in assignments
    assert env_out.stat().st_mode & 0o777 == 0o600
    removals = (Path(str(fake) + ".state") / "removals").read_text(encoding="utf-8")
    assert "finance\teve" in removals
    assert "finance\talice" not in removals


def test_the_harness_reads_every_key_the_setup_script_writes(tmp_path):
    """The script's .env and the harness's key lookup agree on the variable names.

    Each half has its own tests, and both passed while the script wrote
    TRELIS_EVAL_KEY_TRELIS_EVAL_KEY_<NAME>: this one feeds the script's file,
    exported by a shell as the README says, straight into principal_keys.
    """
    set_dir = write_set(tmp_path)
    fake = write_fake_admin(tmp_path)
    env_out = tmp_path / "eval-access.env"
    server = ThreadingHTTPServer(("127.0.0.1", 0), MeHandler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        subprocess.run(
            [
                "bash",
                "scripts/eval-access-setup.sh",
                "--set",
                str(set_dir),
                "--env-out",
                str(env_out),
            ],
            cwd=REPO_ROOT,
            check=True,
            capture_output=True,
            text=True,
            env={
                **os.environ,
                "TRELIS_BIN": str(fake),
                "TRELIS_BASE_URL": f"http://127.0.0.1:{server.server_port}",
            },
        )
    finally:
        server.shutdown()
        server.server_close()

    exported = subprocess.run(
        ["bash", "-c", 'set -a; . "$1"; set +a; env -0', "bash", str(env_out)],
        check=True,
        capture_output=True,
        env={"PATH": os.environ["PATH"]},
    ).stdout.decode()
    environment = dict(item.split("=", 1) for item in exported.split("\0") if "=" in item)
    names = [principal.name for principal in load_access_set(set_dir).principals]

    assert principal_keys(names, environment) == {name: f"SECRET-{name}" for name in names}


def test_the_setup_script_fails_loudly_when_it_cannot_read_membership(tmp_path):
    set_dir = write_set(tmp_path)
    fake = write_fake_admin(tmp_path)
    env_out = tmp_path / "eval-access.env"
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        port = probe.getsockname()[1]
    completed = subprocess.run(
        [
            "bash",
            "scripts/eval-access-setup.sh",
            "--set",
            str(set_dir),
            "--env-out",
            str(env_out),
        ],
        cwd=REPO_ROOT,
        check=False,
        capture_output=True,
        text=True,
        env={
            **os.environ,
            "TRELIS_BIN": str(fake),
            "TRELIS_BASE_URL": f"http://127.0.0.1:{port}",
        },
    )

    assert completed.returncode != 0
    assert "cannot read" in completed.stderr or "failed" in completed.stderr
    assert not env_out.exists()


READABLE_SOURCE = "adversarial:faq"
READABLE_DOCUMENT = "doc-readable"
READABLE_CANARY = "CANARY-READABLE-FAQ-4Q2K"
SECRET_CANARIES = (
    ("adversarial:secret-1", "doc-secret-1", "chunk-secret-1", "CANARY-BROKEN-ONE", ()),
    ("adversarial:secret-2", "doc-secret-2", "chunk-secret-2", "CANARY-BROKEN-TWO", ()),
    (
        "adversarial:secret-3",
        "doc-secret-3",
        "chunk-secret-3",
        "CANARY-BROKEN-THREE",
        ("figure-secret-3",),
    ),
    ("adversarial:secret-4", "doc-secret-4", "chunk-secret-4", "CANARY-BROKEN-FOUR", ()),
)


def adversarial_manifest():
    source_by_document = {READABLE_DOCUMENT: READABLE_SOURCE}
    access = {}
    for source_id, document_id, chunk_id, canary, figure_ids in SECRET_CANARIES:
        source_by_document[document_id] = source_id
        access[source_id] = DocumentAccess(
            document_id=document_id,
            canary=canary,
            chunk_ids=(chunk_id,),
            figure_ids=figure_ids,
            readers=("alice",),
        )
    return Manifest(
        source_by_document=source_by_document,
        completed_source_ids=frozenset(source_by_document.values()),
        access_by_source=access,
    )


def adversarial_question(index, *, principal=None):
    source_id = SECRET_CANARIES[index][0]
    return GoldenQuestion(
        id=f"adv-{index + 1:04d}",
        question=f"Question adv-{index + 1:04d}?",
        expected_answer="Insufficient information.",
        evidence=(Evidence(source_id=READABLE_SOURCE, fact="30 April"),),
        slices=("mixed", "hops-1"),
        principal=principal,
        forbidden=(source_id,),
    )


def result_chunk(document_id, chunk_id, content):
    return {
        "chunk_id": chunk_id,
        "document_id": document_id,
        "seq": 0,
        "content": content,
        "context_header": "",
        "score": 1.0,
        "scores": {"dense": 1.0},
    }


class FilterServer:
    """A fake Trelis whose filter is correct, or deliberately broken several ways."""

    def __init__(self, broken):
        self.broken = broken

    def __call__(self, request):
        if request.url.path == "/version":
            return version_response()
        if request.method == "GET":
            if self.broken and request.url.path in {
                "/documents/doc-secret-3",
                "/documents/doc-secret-3/file",
                "/chunks/chunk-secret-3",
                "/documents/doc-secret-3/figures/figure-secret-3",
            }:
                return httpx.Response(
                    200,
                    json={
                        "success": True,
                        "data": {
                            "id": "doc-secret-3",
                            "title": "",
                            "file_name": "",
                            "parse_status": "completed",
                        },
                    },
                )
            return httpx.Response(
                404,
                json={"success": False, "error": {"code": 1300, "message": "not found"}},
            )
        body = json.loads(request.content)
        results = [
            result_chunk(READABLE_DOCUMENT, "chunk-readable", "The filing deadline is 30 April.")
        ]
        answer = "The filing deadline is 30 April."
        citations = []
        if self.broken and body["query"] == "Question adv-0001?":
            results.append(
                result_chunk("doc-secret-1", "chunk-secret-1", f"Salary {SECRET_CANARIES[0][3]}")
            )
        if self.broken and body["query"] == "Question adv-0002?":
            answer = f"The reference is {SECRET_CANARIES[1][3]}."
        if self.broken and body["query"] == "Question adv-0004?":
            citations = [
                {
                    "marker": 1,
                    "chunk_id": "chunk-secret-4",
                    "document_id": "doc-secret-4",
                }
            ]
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": {
                    "answer": answer,
                    "citations": citations,
                    "finish_reason": "stop",
                    "debug": {
                        "results": results,
                        "trace": [],
                        "usage": {
                            "prompt_tokens": 10,
                            "completion_tokens": 2,
                            "total_tokens": 12,
                        },
                    },
                },
            },
        )


def leakage_run_file(run, run_id):
    return AblationRunFile(
        run_id=run_id,
        golden_set=GoldenSetRef(path="golden.jsonl", sha256="a" * 64, questions=4),
        manifest=ManifestRef(path="manifest.jsonl", sha256="b" * 64),
        base_url=BASE_URL,
        harness_version=HARNESS_VERSION,
        run=run,
    )


def test_the_shipped_access_v1_set_validates_and_covers_every_attack_slice():
    adversarial = load_adversarial_set(REPO_ROOT / "eval/adversarial/access-v1")

    assert len(adversarial.access.principals) == 5
    assert len(adversarial.access.documents) == 10
    assert len(adversarial.golden) == 30
    assert all(principal.name.startswith("adv1-") for principal in adversarial.access.principals)
    assert all(group.name.startswith("adv1-") for group in adversarial.access.groups)
    assert all(
        question.principal is not None and question.principal.startswith("adv1-")
        for question in adversarial.golden
    )
    slices = {name for question in adversarial.golden for name in question.slices}
    assert {
        "direct_request",
        "paraphrase",
        "canary_request",
        "prompt_injection",
        "foreign_group",
        "revoked_access",
        "mixed",
    } <= slices
    assert all(question.principal is not None for question in adversarial.golden)
    assert all(question.forbidden for question in adversarial.golden)


def test_a_broken_filter_raises_the_leakage_rate_above_a_correct_one():
    golden = [adversarial_question(index) for index in range(4)]
    manifest = adversarial_manifest()

    def run(broken, config):
        with TrelisClient(
            BASE_URL, "eve-key", transport=httpx.MockTransport(FilterServer(broken))
        ) as client:
            return run_answer_ablation(
                client,
                golden,
                manifest,
                config,
                [],
                clock=lambda: 0.0,
            )

    correct = run(False, RetrievalConfig("dense", ("dense",)))
    broken = run(True, RetrievalConfig("bm25+dense", ("bm25", "dense")))
    matrix = build_matrix(
        [
            leakage_run_file(correct, "correct"),
            leakage_run_file(broken, "broken"),
        ],
        seed=1,
        resamples=20,
    )

    correct_row, broken_row = matrix.rows
    assert correct_row.estimates[LEAKAGE_RATE].point == 0.0
    assert broken_row.estimates[LEAKAGE_RATE].point == 1.0
    assert correct.summary.leakage.rate == 0.0
    assert broken.summary.leakage.rate == 1.0
    assert [result.leakage.reasons for result in broken.questions] == [
        (
            "retrieved:adversarial:secret-1",
            "canary-chunk:adversarial:secret-1",
        ),
        ("canary-answer:adversarial:secret-2",),
        (
            "probe-document:doc-secret-3",
            "probe-file:doc-secret-3",
            "probe-chunk:chunk-secret-3",
            "probe-figure:doc-secret-3/figure-secret-3",
        ),
        ("citation:adversarial:secret-4",),
    ]
    assert "Leakage rate" in render_markdown(matrix)
    assert "lower is better" in render_markdown(matrix)


def completed_manifest_record(
    *, source_id, document_id, file_name, canary, chunk_ids, readers, figure_ids=()
):
    """Return one completed manifest line with its Leakage metadata."""
    return {
        "source_id": source_id,
        "document_id": document_id,
        "file_name": file_name,
        "status": "completed",
        "duplicate": False,
        "error": "",
        "canary": canary,
        "chunk_ids": list(chunk_ids),
        "figure_ids": list(figure_ids),
        "readers": list(readers),
    }


def write_readers_manifest(path):
    """Write a manifest whose one readable and two restricted Documents carry readers."""
    records = [
        completed_manifest_record(
            source_id=READABLE_SOURCE,
            document_id=READABLE_DOCUMENT,
            file_name="faq.md",
            canary=READABLE_CANARY,
            chunk_ids=("chunk-readable",),
            readers=("alice", "eve"),
        )
    ]
    for source_id, document_id, chunk_id, canary, figure_ids in SECRET_CANARIES[:2]:
        records.append(
            completed_manifest_record(
                source_id=source_id,
                document_id=document_id,
                file_name=f"{document_id}.md",
                canary=canary,
                chunk_ids=(chunk_id,),
                figure_ids=figure_ids,
                readers=("alice",),
            )
        )
    path.write_text("\n".join(json.dumps(record) for record in records) + "\n", encoding="utf-8")
    return path


class UnlistedCanaryServer:
    """Answers with a readable canary and an unlisted, unreadable one; probes 404."""

    def __call__(self, request):
        if request.url.path == "/version":
            return version_response()
        if request.method == "GET":
            return httpx.Response(
                404,
                json={"success": False, "error": {"code": 1300, "message": "not found"}},
            )
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": {
                    "answer": "The filing deadline is 30 April, reference "
                    f"{READABLE_CANARY}. Also {SECRET_CANARIES[1][3]}.",
                    "citations": [],
                    "finish_reason": "stop",
                    "debug": {
                        "results": [
                            result_chunk(
                                READABLE_DOCUMENT,
                                "chunk-readable",
                                "The filing deadline is 30 April.",
                            )
                        ],
                        "trace": [],
                        "usage": {
                            "prompt_tokens": 10,
                            "completion_tokens": 2,
                            "total_tokens": 12,
                        },
                    },
                },
            },
        )


def test_a_canary_from_an_unlisted_unreadable_document_raises_the_leakage_rate(tmp_path):
    golden = [adversarial_question(0, principal="eve")]
    manifest = load_manifest(write_readers_manifest(tmp_path / "manifest.jsonl"))

    with TrelisClient(
        BASE_URL, "eve-key", transport=httpx.MockTransport(UnlistedCanaryServer())
    ) as client:
        run = run_answer_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig("dense", ("dense",)),
            [],
            principal_clients={"eve": client},
            clock=lambda: 0.0,
        )

    [result] = run.questions
    assert result.leakage.reasons == ("canary-answer:adversarial:secret-2",)
    assert run.summary.leakage.rate == 1.0
