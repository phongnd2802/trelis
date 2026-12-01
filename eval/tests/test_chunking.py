"""Tests for the chunking variants file (ticket #272)."""

import pytest

from trelis_eval.chunking import ChunkingVariant, VariantError, load_variants


def write_variants(tmp_path, body):
    path = tmp_path / "variants.yaml"
    path.write_text(body, encoding="utf-8")
    return path


def test_load_variants_reads_names_and_chunking(tmp_path):
    path = write_variants(
        tmp_path,
        """
- name: tok512
  chunking:
    chunk_size: 512
    chunk_overlap: 80
- name: parent
  chunking:
    parent_child: true
    parent_chunk_size: 2048
""",
    )

    assert load_variants(path) == (
        ChunkingVariant(name="tok512", chunking={"chunk_size": 512, "chunk_overlap": 80}),
        ChunkingVariant(name="parent", chunking={"parent_child": True, "parent_chunk_size": 2048}),
    )


def test_the_instance_name_is_prefixed_and_the_env_maps_each_key():
    variant = ChunkingVariant(
        name="tok512",
        chunking={"chunk_size": 512, "parent_child": False, "strategy": "recursive"},
    )

    assert variant.instance_name == "chunk_tok512"
    assert variant.env() == {
        "TRELIS_CHUNKING_CHUNK_SIZE": "512",
        "TRELIS_CHUNKING_PARENT_CHILD": "false",
        "TRELIS_CHUNKING_STRATEGY": "recursive",
    }


@pytest.mark.parametrize(
    ("body", "match"),
    [
        ("", "expected a YAML list"),
        ("name: tok512\n", "expected a YAML list"),
        ("[]\n", "needs at least one variant"),
        ("- tok512\n", "expected a YAML mapping"),
        ("- name: tok512\n  chunking: {chunk_size: 512}\n  extra: 1\n", "unknown key"),
        ("- name: Tok512\n  chunking: {chunk_size: 512}\n", "must match"),
        ("- name: tok-512\n  chunking: {chunk_size: 512}\n", "must match"),
        ("- name: ''\n  chunking: {chunk_size: 512}\n", "must match"),
        ("- chunking: {chunk_size: 512}\n", "must match"),
        (
            "- name: a\n  chunking: {chunk_size: 512}\n- name: a\n  chunking: {chunk_size: 256}\n",
            "duplicate name",
        ),
        ("- name: a\n", "missing 'chunking'"),
        ("- name: a\n  chunking: 512\n", "must be a mapping"),
        ("- name: a\n  chunking: {}\n", "at least one key"),
        ("- name: a\n  chunking: {chunk_size: [512]}\n", "string, number or boolean"),
        ("- name: a\n  chunking: {chunk_size: {value: 512}}\n", "string, number or boolean"),
        ("- name: a\n  chunking: {chunk_size: null}\n", "string, number or boolean"),
        ("- name: a\n  chunking: {chunk-size: 512}\n", "chunking key"),
    ],
)
def test_load_variants_rejects_an_invalid_file(tmp_path, body, match):
    path = write_variants(tmp_path, body)

    with pytest.raises(VariantError, match=match):
        load_variants(path)


def test_load_variants_collects_every_problem(tmp_path):
    path = write_variants(
        tmp_path,
        """
- name: Bad
  chunking: {}
- name: Bad
  chunking: {chunk_size: 512}
""",
    )

    with pytest.raises(VariantError) as raised:
        load_variants(path)

    message = str(raised.value)
    assert "variant 1: 'name' must match" in message
    assert "variant 1: 'chunking' must set at least one key" in message
    assert "variant 2: duplicate name 'Bad'" not in message


def test_load_variants_names_an_unreadable_path(tmp_path):
    path = tmp_path / "missing.yaml"

    with pytest.raises(VariantError, match="cannot read"):
        load_variants(path)


def test_load_variants_reports_invalid_yaml(tmp_path):
    path = write_variants(tmp_path, "- name: [\n")

    with pytest.raises(VariantError, match="invalid YAML"):
        load_variants(path)
