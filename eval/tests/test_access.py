"""Tests for per-Principal API keys and the adversarial access set."""

import pytest

from trelis_eval.access import principal_key_env, principal_keys


def test_principal_key_env_upper_cases_and_replaces_non_alphanumerics():
    assert principal_key_env("alice") == "TRELIS_EVAL_KEY_ALICE"
    assert principal_key_env("Nguyễn Văn A.") == "TRELIS_EVAL_KEY_NGUY_N_V_N_A_"
    assert principal_key_env("eval-runner") == "TRELIS_EVAL_KEY_EVAL_RUNNER"


def test_principal_keys_reads_the_environment_by_principal_name():
    keys = principal_keys(
        ["alice", "Nguyễn Văn A."],
        {
            "TRELIS_EVAL_KEY_ALICE": "alice-key",
            "TRELIS_EVAL_KEY_NGUY_N_V_N_A_": "nguyen-key",
        },
    )

    assert keys == {
        "alice": "alice-key",
        "Nguyễn Văn A.": "nguyen-key",
    }


def test_a_missing_principal_key_names_the_principal_and_environment_variable():
    with pytest.raises(ValueError, match=r"alice.*TRELIS_EVAL_KEY_ALICE"):
        principal_keys(["alice"], {})


def test_two_principals_that_share_an_environment_name_are_rejected():
    with pytest.raises(ValueError, match="environment name"):
        principal_keys(
            ["a.b", "a_b"],
            {
                "TRELIS_EVAL_KEY_A_B": "one",
            },
        )
