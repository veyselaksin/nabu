"""Install the pinned Apache-2.0 Nabra ONNX voice for direct IPA inference in Go."""

from __future__ import annotations

import hashlib
import json
import os
import shutil
import urllib.request
from pathlib import Path

from nabu_tts.paths import checkpoint_dir

REPO = "marwanelamami/Nabra-82M-v0.1-ONNX"
REVISION = "85065b0be8573aefb401f8f53e7edc37d6556186"
FILES = {
    "nabra_fp32.onnx": "1a9ff2190c1a2f7d3d0278b6a661e8db63e4794a4f8bd9410027046bde3e7a7e",
    "voices_af_msa.pt": "9324145629d870a899078ef0a70eabc0706c219ccbf002fa6a18278a201c9664",
    "vocab.json": "04fca6a30e124ac7dd3c006cd531af278e4b68f320171e4389adb0cb6e5cf486",
    "README.md": "50cc0d3efaefa6ea05f6dc36a1724f40a43676a6d32b55d4000cbeb9f9cd83fa",
}


def sha256(path: Path) -> str:
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def fetch(filename: str, cache: Path) -> Path:
    target = cache / filename
    expected = FILES[filename]
    if target.exists() and sha256(target) == expected:
        return target
    temporary = target.with_suffix(target.suffix + ".partial")
    url = f"https://huggingface.co/{REPO}/resolve/{REVISION}/{filename}"
    print(f"Downloading {filename} to {target}", flush=True)
    with urllib.request.urlopen(url, timeout=120) as response, temporary.open("wb") as output:
        shutil.copyfileobj(response, output, length=1024 * 1024)
    if sha256(temporary) != expected:
        raise ValueError(f"SHA-256 mismatch for {filename}; the incomplete file was not installed")
    temporary.replace(target)
    return target


def main() -> int:
    import numpy as np
    import torch

    models_root = os.environ.get("MODELS_ROOT")
    if not models_root or not Path(models_root).is_dir():
        raise SystemExit("Set MODELS_ROOT to your mounted model drive before installing this voice")
    cache_root = Path(os.environ.get("HF_HOME", str(Path(models_root) / "cache" / "hf")))
    cache = cache_root / "nabu-pretrained" / "nabra-82m" / REVISION
    cache.mkdir(parents=True, exist_ok=True)
    paths = {name: fetch(name, cache) for name in FILES}
    voice = torch.load(paths["voices_af_msa.pt"], map_location="cpu", weights_only=True)
    if not isinstance(voice, torch.Tensor) or tuple(voice.shape) != (510, 1, 256):
        raise ValueError("Unexpected Nabra voice tensor; expected [510, 1, 256]")
    values = voice.float().numpy().astype("<f4")
    if not np.isfinite(values).all():
        raise ValueError("Voice tensor contains non-finite values")
    output = checkpoint_dir() / "nabra"
    output.mkdir(parents=True, exist_ok=True)
    style_path = output / "af_msa.f32"
    temporary = style_path.with_suffix(".partial")
    temporary.write_bytes(values.tobytes())
    temporary.replace(style_path)
    config = {
        "format": "nabu-kokoro-v1",
        "name": "Nabra-82M · Arabic donor voice",
        "description": (
            "A pretrained Arabic voice reading Nabu's IPA. Egyptian readings are experimental; "
            "the voice's accent and pronunciation have not been validated by an Egyptologist."
        ),
        "model": str(paths["nabra_fp32.onnx"].resolve()),
        "model_sha256": FILES["nabra_fp32.onnx"],
        "voice": style_path.name,
        "voice_sha256": sha256(style_path),
        "speaker": "af_msa",
        "language": "ar",
        "sample_rate": 24000,
        "vocab": json.loads(paths["vocab.json"].read_text()),
        "license": "Apache-2.0",
        "source": f"https://huggingface.co/{REPO}/tree/{REVISION}",
        "base_model": "https://huggingface.co/oddadmix/Nabra-82M-v0.1/tree/adf6abf35c46db5f2b08803b5067a12c759b1ee1",
    }
    descriptor = output / "model.json"
    temporary = descriptor.with_suffix(".partial")
    temporary.write_text(json.dumps(config, ensure_ascii=False, indent=2) + "\n")
    temporary.replace(descriptor)
    print(f"Installed {descriptor}", flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
