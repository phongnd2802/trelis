"""Tests for the versioned judge specs, their fingerprint and the pinned model rule."""

from __future__ import annotations

import hashlib
import json
from pathlib import Path

import pytest
import yaml

from trelis_eval import graders
from trelis_eval.judge_specs import (
    DEFAULT_JUDGES,
    JudgeSpecError,
    default_judge_specs,
    is_pinned_model,
    load_judge_specs,
    matches_inferred_spec,
)

# The committed specs' fingerprints. A spec edit turns this red; choose one:
# bump the Grader's `major` because Grades are no longer comparable, or update
# the fingerprint because they still are.
PINNED_FINGERPRINTS = {
    ("citation_precision", 1): "b9d89f5e35b3",
    ("correctness", 1): "3e55440d64d3",
    ("faithfulness", 2): "ec21229ed792",
}

CORRECTNESS_PROMPT = (
    "You check whether a candidate answer says the same thing as the expected answer.\n"
    "Question: What is the capital of France?\n"
    "Expected answer: Paris\n"
    "Candidate answer: Lyon\n"
    "Reply with JSON only, no prose and no code fence, in this shape: "
    '{"correct": true, "rationale": "one short sentence"}; '
    "set correct to false when the answers disagree."
)

CORRECTNESS_TEMPLATE = (
    "You check whether a candidate answer says the same thing as the expected answer.\n"
    "Question: {question}\n"
    "Expected answer: {expected_answer}\n"
    "Candidate answer: {answer}\n"
    "Reply with JSON only, no prose and no code fence, in this shape: "
    '{{"correct": true, "rationale": "one short sentence"}}; '
    "set correct to false when the answers disagree."
)

FAITHFULNESS_PROMPT = (
    "You check whether an answer is faithful to the sources it cites.\n"
    "Question: Where did the mission launch?\n"
    "Answer: It launched from Earth [1].\n"
    "Cited sources:\n"
    "[1] The mission launched in 2024.\n"
    "Treat these as not factual claims, and do not list them: saying the answer "
    "could not be found, declining to answer, and statements about what the "
    "provided sources do or do not contain.\n"
    "List every factual claim the answer makes about the world, and say whether "
    "the cited sources support it. If the answer cites no source, every such "
    "claim is unsupported.\n"
    "Reply with JSON only, no prose and no code fence, in this shape: "
    '{"claims": [{"claim": "one factual claim", "supported": true}], '
    '"rationale": "one short sentence"}.'
)

CITATION_PRECISION_PROMPT = (
    "You check whether each source an answer cites supports the statement its marker "
    "is attached to.\n"
    "Answer: It launched in 2024 [1].\n"
    "Cited sources:\n"
    "[1] The mission launched in 2024.\n"
    "For each cited marker in the answer, say whether that source supports what the "
    "marker is cited for. Judge every cited marker exactly once.\n"
    "Reply with JSON only, no prose and no code fence, in this shape: "
    '{"citations": [{"marker": 1, "supported": true}], '
    '"rationale": "one short sentence"}.'
)


def valid_spec(name="correctness", **overrides):
    """Build one valid decoded spec, before YAML formatting."""
    grader = name if name in graders.judge_grader_names() else "correctness"
    spec = {
        "name": name,
        "major": 1,
        "model": "qwen3.8-flash",
        "params": {"temperature": 0},
        "parser": graders.grader_parser(grader),
        "prompt": "\n".join(
            f"{field}: {{{field}}}" for field in graders.grader_placeholders(grader)
        ),
    }
    spec.update(overrides)
    return spec


def write_spec(directory: Path, name="correctness", text=None, **overrides):
    """Write one spec file and return its path."""
    path = directory / f"{name}.yaml"
    if text is None:
        text = yaml.safe_dump(valid_spec(name, **overrides), sort_keys=False)
    path.write_text(text, encoding="utf-8")
    return path


def test_the_committed_specs_render_the_prompts_the_graders_sent_before():
    specs = default_judge_specs()

    assert (
        specs[graders.CORRECTNESS].prompt.format(
            question="What is the capital of France?", expected_answer="Paris", answer="Lyon"
        )
        == CORRECTNESS_PROMPT
    )
    assert (
        specs[graders.FAITHFULNESS].prompt.format(
            question="Where did the mission launch?",
            answer="It launched from Earth [1].",
            sources="[1] The mission launched in 2024.",
        )
        == FAITHFULNESS_PROMPT
    )
    assert (
        specs[graders.CITATION_PRECISION].prompt.format(
            answer="It launched in 2024 [1].",
            sources="[1] The mission launched in 2024.",
        )
        == CITATION_PRECISION_PROMPT
    )


def test_every_spec_fingerprint_is_pinned():
    actual = {(spec.name, spec.major): spec.fingerprint for spec in default_judge_specs().values()}

    assert actual == PINNED_FINGERPRINTS, (
        "A judge spec changed. Either bump its `major` in eval/judges/<name>.yaml "
        "because its Grades are no longer comparable, or update PINNED_FINGERPRINTS "
        "in this test because they are. The fingerprint is the first 12 hex characters "
        "of the canonical digest described in eval/docs/metrics.md."
    )


def test_the_committed_specs_and_graders_share_one_judge_model_and_temperature():
    specs = default_judge_specs()

    assert {spec.model for spec in specs.values()} == {"qwen3.8-flash"}
    assert {tuple(spec.params.items()) for spec in specs.values()} == {(("temperature", 0),)}


@pytest.mark.parametrize(
    ("model", "pinned"),
    [
        ("gpt-4.1-2025-04-14", True),
        ("gpt-4o-2024-08-06", True),
        ("claude-3-7-sonnet-20250219", True),
        ("claude-3-5-haiku@20241022", True),
        ("anthropic.claude-3-5-sonnet-20241022-v2:0", True),
        ("gemini-2.0-flash-001", True),
        ("mistral-large-2411", True),
        ("deepseek-v4-flash-0731", True),
        ("qwen3.8-flash-0731", True),
        ("qwen3.8-flash", True),
        ("gemini-2.5-pro-preview-05-06", False),
        ("gemini-exp-1206", False),
        ("model-v2-2024", False),
        ("foo/2024", False),
        ("llama-3.1-8b-2024", False),
        ("gpt-4o", False),
        ("gpt-4.1", False),
        ("claude-sonnet-latest", False),
        ("gemini-2.5-pro-preview", False),
        ("o3", False),
        ("", False),
    ],
)
def test_is_pinned_model_accepts_a_provider_snapshot_and_refuses_an_alias(model, pinned):
    assert is_pinned_model(model) is pinned


def test_a_spec_with_an_alias_model_is_refused_with_the_file_and_model(tmp_path):
    path = write_spec(tmp_path, model="gpt-4o")

    with pytest.raises(JudgeSpecError) as caught:
        load_judge_specs(tmp_path)

    message = str(caught.value)
    assert str(path) in message
    assert "gpt-4o" in message
    assert "pinned" in message


def test_a_permissive_load_keeps_an_alias_spec_for_the_report(tmp_path):
    write_spec(tmp_path, model="gpt-4o")

    spec = load_judge_specs(tmp_path, require_pinned=False)["correctness"]

    assert spec.model == "gpt-4o"
    assert spec.model_pinned is False


def test_the_inferred_rule_needs_both_the_model_and_the_major():
    spec = default_judge_specs()["faithfulness"]

    assert matches_inferred_spec(spec.model, spec.major, spec)
    assert not matches_inferred_spec("another-model", spec.major, spec)
    assert not matches_inferred_spec(spec.model, spec.major + 1, spec)


def test_a_spec_name_must_match_its_file_stem(tmp_path):
    path = write_spec(tmp_path, name="correctness", text=None)
    path.write_text(yaml.safe_dump(valid_spec("faithfulness"), sort_keys=False), encoding="utf-8")

    with pytest.raises(JudgeSpecError, match="file name"):
        load_judge_specs(tmp_path)


def test_a_spec_must_name_a_registered_judge_grader(tmp_path):
    write_spec(tmp_path, name="not_a_grader", text=None)
    path = tmp_path / "not_a_grader.yaml"
    path.write_text(yaml.safe_dump(valid_spec("not_a_grader"), sort_keys=False), encoding="utf-8")

    with pytest.raises(JudgeSpecError, match="registered judge Grader"):
        load_judge_specs(tmp_path)


def test_major_must_be_a_positive_integer(tmp_path):
    write_spec(tmp_path, major=0)

    with pytest.raises(JudgeSpecError, match="major"):
        load_judge_specs(tmp_path)


def test_params_must_be_a_flat_map_of_scalars(tmp_path):
    write_spec(tmp_path, params={"temperature": 0, "stop": ["\n"]})

    with pytest.raises(JudgeSpecError, match="params"):
        load_judge_specs(tmp_path)


def test_params_must_not_override_the_model_or_messages(tmp_path):
    write_spec(tmp_path, params={"temperature": 0, "model": "someone-else"})

    with pytest.raises(JudgeSpecError, match="params"):
        load_judge_specs(tmp_path)


def test_a_parser_the_grader_does_not_declare_is_refused(tmp_path):
    write_spec(tmp_path, parser="prompt-v1")

    with pytest.raises(JudgeSpecError, match="parser"):
        load_judge_specs(tmp_path)


def test_a_prompt_must_fill_exactly_the_placeholders_the_grader_fills(tmp_path):
    write_spec(tmp_path, prompt="Question: {question}\nCandidate answer: {answer}\n")

    with pytest.raises(JudgeSpecError, match="expected_answer"):
        load_judge_specs(tmp_path)


def test_a_comment_or_formatting_change_does_not_move_a_fingerprint(tmp_path):
    first_dir = tmp_path / "one"
    second_dir = tmp_path / "two"
    first_dir.mkdir()
    second_dir.mkdir()
    write_spec(first_dir, prompt=CORRECTNESS_TEMPLATE)
    write_spec(
        second_dir,
        text=(
            "# The correctness judge, version 1.\n"
            "name: correctness\n"
            "major: 1\n"
            "model: qwen3.8-flash\n"
            "params: {temperature: 0}\n"
            "parser: verdict-v1\n"
            "prompt: |-\n"
            "  You check whether a candidate answer says the same thing as the expected answer.\n"
            "  Question: {question}\n"
            "  Expected answer: {expected_answer}\n"
            "  Candidate answer: {answer}\n"
            "  Reply with JSON only, no prose and no code fence, in this shape: "
            '{{"correct": true, "rationale": "one short sentence"}}; '
            "set correct to false when the answers disagree.\n"
        ),
    )

    first = load_judge_specs(first_dir)["correctness"]
    second = load_judge_specs(second_dir)["correctness"]

    assert first.prompt == second.prompt
    assert first.fingerprint == second.fingerprint


@pytest.mark.parametrize(
    "change",
    [
        {"major": 2},
        {"model": "qwen3.8-flash-0731"},
        {"params": {"temperature": 1}},
        {
            "prompt": "Question: {question}\nExpected answer: {expected_answer}\n"
            "Candidate answer: {answer}\nReply with JSON only."
        },
    ],
)
def test_any_field_change_moves_a_fingerprint(tmp_path, change):
    first_dir = tmp_path / "one"
    second_dir = tmp_path / "two"
    first_dir.mkdir()
    second_dir.mkdir()
    write_spec(first_dir)
    write_spec(second_dir, **change)

    first = load_judge_specs(first_dir)["correctness"]
    second = load_judge_specs(second_dir)["correctness"]

    assert first.fingerprint != second.fingerprint


def test_the_pinned_fingerprint_does_not_depend_on_the_yaml_style(tmp_path):
    data = valid_spec()
    canonical = {key: data[key] for key in ("name", "major", "model", "params", "parser", "prompt")}
    encoded = json.dumps(canonical, sort_keys=True, separators=(",", ":"), ensure_ascii=False)
    expected = hashlib.sha256(encoded.encode()).hexdigest()[:12]

    write_spec(tmp_path)

    assert load_judge_specs(tmp_path)["correctness"].fingerprint == expected


def test_the_default_specs_live_under_eval_judges():
    assert DEFAULT_JUDGES == Path(__file__).resolve().parents[1] / "judges"
    assert set(default_judge_specs()) == set(graders.judge_grader_names())
