"""Fala um texto em pt-BR com voz de IA, tudo no próprio computador (Chatterbox Multilingual, licença MIT, ONNX na CPU).

Roda no Python de ~/.whatsapp-mcp/whisper-venv, que já tem onnxruntime, tokenizers e huggingface_hub.
Uso: python voz.py <pedido.json>   {"text", "voice", "emotion", "seed", "out"}
     python voz.py --baixar        baixa o modelo (cerca de 1,5 GB, uma vez só)
"""
import json
import os
import subprocess
import sys
import unicodedata
import wave
from pathlib import Path

REPO = "onnx-community/chatterbox-multilingual-ONNX"
REVISION = "452d3f434aa592098f1eedac9099f33642ab2da5"  # pinned: the files can't change under us
FILES = ["tokenizer.json", "default_voice.wav"] + [
    f"onnx/{n}.{ext}" for n in ("speech_encoder", "embed_tokens", "language_model_q4", "conditional_decoder")
    for ext in ("onnx", "onnx_data")]
RATE = 24000
START, STOP = 6561, 6562  # speech tokens
MAX_TOKENS = 500  # 25 per second
REF_DIR = Path.home() / ".whatsapp-mcp" / "voz"
WINDOWS_VOICES = {"homem": "Daniel", "mulher": "Maria"}

# The model copies accent and energy from a reference voice; its own default one has a foreign accent in Portuguese.
# So the reference is a lively sentence spoken by the pt-BR voices that come with Windows.
WINRT = r"""
param($voice, $out)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Runtime.WindowsRuntime
[void][Windows.Media.SpeechSynthesis.SpeechSynthesizer,Windows.Media.SpeechSynthesis,ContentType=WindowsRuntime]
$as = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1' } | Select-Object -First 1
$s = New-Object Windows.Media.SpeechSynthesis.SpeechSynthesizer
$v = [Windows.Media.SpeechSynthesis.SpeechSynthesizer]::AllVoices | Where-Object { $_.DisplayName -like "*$voice*" -and $_.Language -eq 'pt-BR' } | Select-Object -First 1
if (-not $v) { exit 3 }
$s.Voice = $v
$t = 'Fala, galera! Hoje &#233; dia de correr! Vamos juntos, com muita energia e alegria! Acorda, levanta e vem com a gente! Ningu&#233;m fica para tr&#225;s!'
$x = '<speak version="1.0" xmlns="http://www.w3.org/2001/10/synthesis" xml:lang="pt-BR"><prosody rate="+5%" pitch="+20%" volume="100">' + $t + '</prosody></speak>'
$k = $as.MakeGenericMethod([Windows.Media.SpeechSynthesis.SpeechSynthesisStream]).Invoke($null, @($s.SynthesizeSsmlToStreamAsync($x)))
$k.Wait()
$n = [System.IO.WindowsRuntimeStreamExtensions]::AsStreamForRead($k.Result)
$f = [IO.File]::Create($out); $n.CopyTo($f); $f.Close()
"""

FX = ("silenceremove=start_periods=1:start_threshold=-35dB,areverse,silenceremove=start_periods=1:start_threshold=-35dB,"
      "areverse,highpass=f=100,acompressor=threshold=0.1:ratio=4:attack=4:release=90:makeup=2,apad=pad_dur=0.25,"
      "loudnorm=I=-13:TP=-1.5,aresample=48000")


def model_files() -> dict:
    """Local path of each model file, or {} when something is missing."""
    from huggingface_hub import try_to_load_from_cache
    found = {f: try_to_load_from_cache(REPO, f, revision=REVISION) for f in FILES}
    return found if all(isinstance(p, str) for p in found.values()) else {}


def download():
    os.environ["HF_HUB_DISABLE_TELEMETRY"] = "1"
    from huggingface_hub import hf_hub_download
    for f in FILES:
        hf_hub_download(REPO, f, revision=REVISION)


def full_speed():
    """Windows slows background processes down (EcoQoS), which made each sentence take minutes."""
    if sys.platform != "win32":
        return
    import ctypes

    class State(ctypes.Structure):
        _fields_ = [("version", ctypes.c_ulong), ("control", ctypes.c_ulong), ("state", ctypes.c_ulong)]
    k = ctypes.windll.kernel32
    k.GetCurrentProcess.restype = ctypes.c_void_p
    state = State(1, 1, 0)
    k.SetProcessInformation(ctypes.c_void_p(k.GetCurrentProcess()), 4, ctypes.byref(state), ctypes.sizeof(state))


def reference(voice: str, files: dict) -> str:
    name = WINDOWS_VOICES.get(voice)
    if name and sys.platform == "win32":
        REF_DIR.mkdir(parents=True, exist_ok=True)
        ref = REF_DIR / f"ref_{voice}.wav"
        if not ref.exists():
            script, tmp = REF_DIR / "ref.ps1", REF_DIR / f"ref_{voice}.tmp"
            script.write_text(WINRT, encoding="ascii")
            r = subprocess.run(["powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", str(script),
                                name, str(tmp)], capture_output=True, stdin=subprocess.DEVNULL)
            if r.returncode == 0 and tmp.exists() and tmp.stat().st_size > 50_000:
                tmp.replace(ref)
        if ref.exists():
            return str(ref)
    if voice != "padrao":
        print("voz pt-BR do Windows não encontrada; usei a voz padrão do modelo, que pode ter sotaque", file=sys.stderr)
    return files["default_voice.wav"]


def speak(text: str, out: str, voice: str = "homem", emotion: float = 0.9, seed: int = 2):
    import numpy as np
    import onnxruntime as ort
    from tokenizers import Tokenizer
    files = model_files()
    if not files:
        raise RuntimeError("modelo de voz não baixado")
    full_speed()
    opts = ort.SessionOptions()
    opts.intra_op_num_threads = max(1, min(6, (os.cpu_count() or 4) - 2))
    opts.log_severity_level = 3

    def session(name):
        return ort.InferenceSession(files[f"onnx/{name}.onnx"], opts, providers=["CPUExecutionProvider"])
    encoder, embed, lm = session("speech_encoder"), session("embed_tokens"), session("language_model_q4")

    raw = subprocess.run(["ffmpeg", "-nostdin", "-v", "error", "-i", reference(voice, files), "-t", "10", "-ac", "1", "-ar",
                          str(RATE), "-f", "f32le", "-"], capture_output=True, check=True).stdout
    cond, prompt, speaker, feats = encoder.run(None, {"audio_values": np.frombuffer(raw, np.float32)[None].copy()})

    def embeds(ids, pos):
        return embed.run(None, {"input_ids": ids, "position_ids": pos, "exaggeration": np.array([emotion], np.float32)})[0]
    ids = np.array([Tokenizer.from_file(files["tokenizer.json"]).encode("[pt]" + unicodedata.normalize("NFKD", text.lower())).ids], np.int64)
    pos = np.where(ids >= START, 0, np.arange(ids.shape[1])[None] - 1).astype(np.int64)
    x = np.concatenate([cond, embeds(ids, pos)], 1)
    # Classifier-free guidance: a second pass without the text keeps the speech close to what was written.
    blind = x.copy()
    blind[0, cond.shape[1]:][ids[0] < START] = 0
    x, guidance = np.concatenate([x, blind], 0), 0.4
    past = {i.name: np.zeros([2, 16, 0, 64], np.float32) for i in lm.get_inputs() if i.name.startswith("past")}
    mask = np.ones(x.shape[:2], np.int64)
    rng, tokens = np.random.default_rng(seed), [START]
    for i in range(MAX_TOKENS):
        res = lm.run(None, dict(inputs_embeds=x, attention_mask=mask, **past))
        two = res[0][:, -1].astype(np.float64)
        logits = two[0] + guidance * (two[0] - two[1])
        seen = list(set(tokens))
        logits[seen] = np.where(logits[seen] < 0, logits[seen] * 1.3, logits[seen] / 1.3)
        p = np.exp((logits - logits.max()) / 0.7)
        p[p < 0.05 * p.max()] = 0
        t = int(rng.choice(len(p), p=p / p.sum()))
        if t == STOP:
            break
        tokens.append(t)
        x = np.repeat(embeds(np.array([[t]], np.int64), np.array([[i + 1]], np.int64)), 2, 0)
        mask = np.concatenate([mask, np.ones((2, 1), np.int64)], 1)
        past = dict(zip(past, res[1:]))
    else:
        raise RuntimeError("a fala não terminou; use um texto mais curto ou outra seed")
    speech = np.array([[t for t in tokens if t < START]], np.int64)
    if not speech.size:
        raise RuntimeError("não saiu fala; tente outra seed")
    wav = session("conditional_decoder").run(None, {"speech_tokens": np.concatenate([prompt, speech], 1),
                                                    "speaker_embeddings": speaker, "speaker_features": feats})[0].squeeze()
    tmp = out + ".raw.wav"
    try:
        with wave.open(tmp, "wb") as f:
            f.setnchannels(1)
            f.setsampwidth(2)
            f.setframerate(RATE)
            f.writeframes((np.clip(wav / max(float(np.abs(wav).max()), 1e-6) * 0.95, -1, 1) * 32767).astype("<i2").tobytes())
        subprocess.run(["ffmpeg", "-nostdin", "-v", "error", "-y", "-i", tmp, "-af", FX, out], check=True, capture_output=True)
    finally:
        Path(tmp).unlink(missing_ok=True)
    with wave.open(out) as f:
        return f.getnframes() / f.getframerate()


def main() -> int:
    sys.stdout.reconfigure(encoding="utf-8")
    sys.stderr.reconfigure(encoding="utf-8")
    try:
        if sys.argv[1] == "--baixar":
            download()
        elif sys.argv[1] == "--tem":
            return 0 if model_files() else 4
        else:
            with open(sys.argv[1], encoding="utf-8") as f:
                print(f"{speak(**json.load(f)):.1f}")
        return 0
    except Exception as e:  # noqa: BLE001 - the caller shows the reason
        print(e, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
