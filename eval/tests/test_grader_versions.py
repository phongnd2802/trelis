"""Each Grader's prompt is pinned to its version.

A Grade means what its Grader's prompt asks the judge, so a prompt edit makes
new Grades incomparable with recorded ones. `gate` only knows that when the
Grader's version changed, so this test goes red on a prompt edit that kept
the version. To change a prompt: bump the Grader's ``*_VERSION`` in graders.py,
add the new prompt's sha256 under the new version below, and keep the old
entries as the record of what each version asked.
"""

from __future__ import annotations

import hashlib

import pytest

from trelis_eval import graders

# sha256 of each Grader's judge prompt template, by (Grader, version).
PROMPT_SHA256 = {
    (graders.CORRECTNESS, 1): "5bd7b622e53ad6d4eb24a256645328b79b3f56f9aedcf1d135ed28fa1bd53965",
    # v1 counted a refusal as an unsupported claim; v2 (#225) excludes it.
    (graders.FAITHFULNESS, 1): "78c041d0c53936320585c2ac4f51a926f4f3d651afed18b8b165f5dac785f06c",
    (graders.FAITHFULNESS, 2): "04f11c1461b7746ca236196c10671ec3b47fa038170c3c2238fcec89818bf387",
    (graders.CITATION_PRECISION, 1): (
        "ce8784e6d09cba1b3cf68319ca8fb677a0d75f0d70a881b4976186bd5948ce4b"
    ),
}

CURRENT = [
    (graders.CORRECTNESS, graders.CORRECTNESS_VERSION, graders._CORRECTNESS_PROMPT),
    (graders.FAITHFULNESS, graders.FAITHFULNESS_VERSION, graders._FAITHFULNESS_PROMPT),
    (
        graders.CITATION_PRECISION,
        graders.CITATION_PRECISION_VERSION,
        graders._CITATION_PRECISION_PROMPT,
    ),
]


@pytest.mark.parametrize(("name", "version", "prompt"), CURRENT, ids=[c[0] for c in CURRENT])
def test_each_grader_prompt_matches_the_hash_pinned_for_its_version(
    name: str, version: int, prompt: str
) -> None:
    digest = hashlib.sha256(prompt.encode()).hexdigest()
    pinned = PROMPT_SHA256.get((name, version))
    assert pinned is not None, (
        f"no prompt hash pinned for {name} v{version}; add "
        f"({name!r}, {version}): {digest!r} to PROMPT_SHA256"
    )
    assert digest == pinned, (
        f"the {name} prompt changed but its version is still {version}: bump "
        f"{name.upper()}_VERSION in graders.py and pin {digest!r} under the new version"
    )


def test_every_registered_grader_has_its_prompt_pinned() -> None:
    assert {name for name, _, _ in CURRENT} == set(graders.default_grader_names())
