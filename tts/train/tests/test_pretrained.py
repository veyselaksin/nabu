import hashlib
import io

import pytest

from nabu_tts import pretrained


def test_fetch_verifies_and_reuses_download(tmp_path, monkeypatch):
    payload = b"voice fixture"
    monkeypatch.setitem(pretrained.FILES, "fixture", hashlib.sha256(payload).hexdigest())
    calls = []

    def download(url, timeout):
        calls.append(url)
        return io.BytesIO(payload)

    monkeypatch.setattr(pretrained.urllib.request, "urlopen", download)
    target = pretrained.fetch("fixture", tmp_path)
    assert target.read_bytes() == payload
    assert pretrained.fetch("fixture", tmp_path) == target
    assert len(calls) == 1
    assert pretrained.REVISION in calls[0]


def test_bad_download_does_not_replace_existing_file(tmp_path, monkeypatch):
    target = tmp_path / "fixture"
    target.write_bytes(b"previous installation")
    monkeypatch.setitem(pretrained.FILES, "fixture", "0" * 64)
    monkeypatch.setattr(
        pretrained.urllib.request, "urlopen", lambda *a, **kw: io.BytesIO(b"corrupted")
    )
    with pytest.raises(ValueError, match="SHA-256 mismatch"):
        pretrained.fetch("fixture", tmp_path)
    assert target.read_bytes() == b"previous installation"
