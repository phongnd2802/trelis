"""Tests for the isolated-instance lifecycle, with every command faked."""

import json

import pytest

from trelis_eval.instance import (
    CommandResult,
    InstanceError,
    IsolatedInstance,
    ModelUsage,
    UsageMark,
)

SMOKE_OUT = "\n".join(
    [
        "export TRELIS_BASE_URL=http://127.0.0.1:8090",
        "export TRELIS_SERVER_ADDR=127.0.0.1:8090",
        "export TRELIS_POSTGRES_DBNAME=trelis_chunk_a",
        "",
    ]
)
KEY_OUT = "principal-id\tsecret-key-never-printed\n"


class RecordingRunner:
    """Answer the lifecycle commands and record every call in order."""

    def __init__(self, *, fail_on=None, smoke_out=SMOKE_OUT, key_out=KEY_OUT):
        self.calls = []
        self.fail_on = fail_on or ""
        self.smoke_out = smoke_out
        self.key_out = key_out

    def __call__(self, argv, env):
        self.calls.append((list(argv), dict(env)))
        joined = " ".join(argv)
        if self.fail_on and self.fail_on in joined:
            return CommandResult(1, "", "the fake step exploded")
        if len(argv) == 3 and argv[1] == "up" and str(argv[0]).endswith("smoke-env.sh"):
            return CommandResult(0, self.smoke_out)
        if "admin" in argv and "key" in argv:
            return CommandResult(0, self.key_out)
        return CommandResult(0)


def make_instance(tmp_path, runner, **overrides):
    values = {
        "name": "chunk_a",
        "roles": ("chat",),
        "root": tmp_path,
        "state_dir": tmp_path / "state",
        "runner": runner,
        "extra_env": {"TRELIS_CHUNKING_CHUNK_SIZE": "512"},
    }
    values.update(overrides)
    return IsolatedInstance(**values)


def commands(runner):
    return [" ".join(argv) for argv, _ in runner.calls]


def test_enter_parses_the_smoke_env_and_creates_the_principal(tmp_path, capsys):
    runner = RecordingRunner()
    instance = make_instance(tmp_path, runner)

    with instance:
        assert instance.base_url == "http://127.0.0.1:8090"
        assert instance.api_key == "secret-key-never-printed"
        assert instance.env["EVAL_TRELIS_URL"] == "http://127.0.0.1:8090"
        assert instance.env["EVAL_STATE_DIR"] == str(tmp_path / "state")
        assert instance.env["EVAL_PROXY_ADDR"] == "127.0.0.1:4101"
        assert instance.env["TRELIS_CHUNKING_CHUNK_SIZE"] == "512"
        assert instance.env["TRELIS_POSTGRES_DBNAME"] == "trelis_chunk_a"

    assert commands(runner) == [
        f"{tmp_path}/scripts/smoke-env.sh down chunk_a",
        f"{tmp_path}/scripts/smoke-env.sh up chunk_a",
        f"{tmp_path}/scripts/eval-stack.sh up passthrough --chat",
        f"{tmp_path}/state/trelis -config config/trelis.yaml admin principal create eval",
        f"{tmp_path}/state/trelis -config config/trelis.yaml admin key create eval",
        f"{tmp_path}/scripts/eval-stack.sh down",
        f"{tmp_path}/scripts/smoke-env.sh down chunk_a",
    ]
    captured = capsys.readouterr()
    assert "secret-key-never-printed" not in captured.out
    assert "secret-key-never-printed" not in captured.err


def test_fresh_false_reuses_an_existing_database(tmp_path):
    runner = RecordingRunner()
    instance = make_instance(tmp_path, runner, fresh=False)

    with instance:
        pass

    assert commands(runner)[0] == f"{tmp_path}/scripts/smoke-env.sh up chunk_a"


def test_extra_env_wins_over_the_smoke_env(tmp_path):
    runner = RecordingRunner(smoke_out=SMOKE_OUT + "export TRELIS_CHUNKING_CHUNK_SIZE=999\n")
    instance = make_instance(tmp_path, runner)

    with instance:
        assert instance.env["TRELIS_CHUNKING_CHUNK_SIZE"] == "512"


def test_an_exception_inside_the_context_still_tears_down(tmp_path):
    runner = RecordingRunner()
    instance = make_instance(tmp_path, runner)

    with pytest.raises(RuntimeError, match="boom"):
        with instance:
            raise RuntimeError("boom")

    assert commands(runner)[-2:] == [
        f"{tmp_path}/scripts/eval-stack.sh down",
        f"{tmp_path}/scripts/smoke-env.sh down chunk_a",
    ]


def test_a_failed_enter_still_tears_down(tmp_path):
    runner = RecordingRunner(fail_on="eval-stack.sh up")
    instance = make_instance(tmp_path, runner)

    with pytest.raises(InstanceError, match="eval-stack up passthrough failed"):
        with instance:
            pass

    assert commands(runner)[-2:] == [
        f"{tmp_path}/scripts/eval-stack.sh down",
        f"{tmp_path}/scripts/smoke-env.sh down chunk_a",
    ]


def test_keep_skips_teardown_and_names_how_to_reach_the_instance(tmp_path, capsys):
    runner = RecordingRunner()
    instance = make_instance(tmp_path, runner, keep=True, fresh=False)

    with instance:
        assert instance.api_key == "secret-key-never-printed"

    assert all(argv[1] != "down" for argv, _ in runner.calls)
    captured = capsys.readouterr()
    assert "instance chunk_a kept up" in captured.err
    assert "TRELIS_POSTGRES_DBNAME=trelis_chunk_a" in captured.err
    assert "admin key create eval" in captured.err
    assert "smoke-env.sh down chunk_a" in captured.err
    assert "secret-key-never-printed" not in captured.out + captured.err


def test_switch_models_restarts_only_the_proxy(tmp_path):
    runner = RecordingRunner()
    instance = make_instance(tmp_path, runner)

    with instance:
        instance.switch_models("record")

    assert f"{tmp_path}/scripts/eval-stack.sh proxy-restart record --chat" in commands(runner)
    restart = next(index for index, (argv, _) in enumerate(runner.calls) if "proxy-restart" in argv)
    assert not any("trelis -config" in command for command in commands(runner)[restart + 1 :])


def test_switch_models_rejects_a_blank_mode_and_a_closed_instance(tmp_path):
    instance = make_instance(tmp_path, RecordingRunner())

    with pytest.raises(InstanceError, match="is not up"):
        instance.switch_models("record")

    with instance:
        with pytest.raises(ValueError, match="must be record, replay or passthrough"):
            instance.switch_models("live")


def test_usage_sums_the_lines_after_a_mark_per_role_and_model(tmp_path):
    state = tmp_path / "state"
    state.mkdir()
    usage_log = state / "usage.jsonl"
    usage_log.write_text(
        json.dumps({"role": "embedding", "model": "m", "prompt_tokens": 10, "total_tokens": 10})
        + "\n",
        encoding="utf-8",
    )
    instance = make_instance(tmp_path, RecordingRunner(), state_dir=state)
    mark = instance.mark()
    with usage_log.open("a", encoding="utf-8") as handle:
        handle.write(
            json.dumps({"role": "embedding", "model": "m", "prompt_tokens": 5, "total_tokens": 5})
            + "\n"
        )
        handle.write(
            json.dumps({"role": "chat", "model": None, "prompt_tokens": 2, "total_tokens": 3})
            + "\n"
        )

    assert instance.usage() == (
        ModelUsage(role="chat", model=None, calls=1, prompt_tokens=2, total_tokens=3),
        ModelUsage(role="embedding", model="m", calls=2, prompt_tokens=15, total_tokens=15),
    )
    assert instance.usage(mark) == (
        ModelUsage(role="chat", model=None, calls=1, prompt_tokens=2, total_tokens=3),
        ModelUsage(role="embedding", model="m", calls=1, prompt_tokens=5, total_tokens=5),
    )
    assert instance.usage(UsageMark(10_000)) == ()


def test_usage_ignores_a_missing_log_and_rejects_a_broken_line(tmp_path):
    instance = make_instance(tmp_path, RecordingRunner())

    assert instance.mark() == UsageMark(0)
    assert instance.usage() == ()

    state = tmp_path / "state"
    state.mkdir(exist_ok=True)
    (state / "usage.jsonl").write_text("not json\n", encoding="utf-8")
    with pytest.raises(ValueError, match="invalid JSON"):
        instance.usage()


def test_usage_rejects_a_malformed_token_count(tmp_path):
    state = tmp_path / "state"
    state.mkdir()
    (state / "usage.jsonl").write_text(
        json.dumps(
            {
                "role": "embedding",
                "model": "m",
                "prompt_tokens": -1,
                "total_tokens": 1,
            }
        )
        + "\n",
        encoding="utf-8",
    )
    instance = make_instance(tmp_path, RecordingRunner(), state_dir=state)

    with pytest.raises(ValueError, match="prompt_tokens"):
        instance.usage()


def test_an_unknown_role_is_rejected(tmp_path):
    with pytest.raises(ValueError, match="unknown instance role"):
        make_instance(tmp_path, RecordingRunner(), roles=("rerank", "embedding"))


def test_an_unreadable_smoke_export_line_fails_before_the_stack_starts(tmp_path):
    runner = RecordingRunner(smoke_out="not an export\n")
    instance = make_instance(tmp_path, runner)

    with pytest.raises(InstanceError, match="unreadable line"):
        with instance:
            pass

    assert not any("eval-stack.sh up" in command for command in commands(runner))
    assert commands(runner)[-1] == f"{tmp_path}/scripts/smoke-env.sh down chunk_a"
