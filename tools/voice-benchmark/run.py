#!/usr/bin/env python3
"""Speak a fixed list of questions to the voice device and measure the whole round trip.

For every question the script says the wake phrase and the question with the Mac's `say`, records
the room with the Mac microphone, waits for the reply to finish, and then joins three sources:

  * the daemon log on the host (speech detection, transcript, model and speech-synthesis timings),
  * the conversation history the daemon keeps (the exact reply text),
  * the recording, transcribed segment by segment (what the speaker really said and when).

It writes a JSON file with every number and a Markdown report. See README.md for how to run it.
Run it with the Python that has aioesphomeapi (the ESPHome install) if you want
--device-volume; everything else needs only the standard library.
"""

import argparse
import datetime as dt
import json
import re
import statistics
import subprocess
import sys
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
DEFAULT_HOST = "robotjoosen@rocket"
MOONSHINE_PYTHON = "~/wyoming/wyoming-moonshine/.venv/bin/python3"
HISTORY_PATH = "~/.local/share/ai-assistant-driver/history/conversation_history.json"
SETTING_KEYS = (
    "LLM_MODEL", "LLM_URL", "LLM_THINK", "LLM_KEEP_ALIVE", "TTS_CHUNKED", "VAD_MIN_SILENCE_MS",
    "STT_PORT", "ESP_HOME_NAME", "ESP_HOME_ADDRESS",
)

LOG_LINE = re.compile(r'^time=(\S+) level=(\S+) msg=("(?:[^"\\]|\\.)*"|\S+)(.*)$')
KEY_VALUE = re.compile(r'(\w+)=("(?:[^"\\]|\\.)*"|\S+)')


# ---------------------------------------------------------------- log parsing


def unquote(value: str) -> str:
    return json.loads(value) if value.startswith('"') else value


def parse_line(line: str) -> dict | None:
    """Turn one daemon log line into {"t": datetime, "msg": str, **fields}, or None."""
    match = LOG_LINE.match(line.strip())
    if not match:
        return None

    stamp, _level, msg, rest = match.groups()
    entry = {"t": dt.datetime.fromisoformat(stamp), "msg": unquote(msg)}
    entry.update({key: unquote(value) for key, value in KEY_VALUE.findall(rest)})
    return entry


def words(text: str) -> list[str]:
    return re.findall(r"[a-z0-9]+", text.lower().replace("per cent", "percent"))


def recall(expected: str, heard: str) -> float:
    """Share of the expected words that appear in what was heard (1.0 when nothing is expected)."""
    wanted = words(expected)
    if not wanted:
        return 1.0

    pool = words(heard)
    hits = 0
    for word in wanted:
        if word in pool:
            pool.remove(word)
            hits += 1
    return hits / len(wanted)


def split_turns(entries: list[dict]) -> list[list[dict]]:
    """Group log entries into voice turns; a turn starts at each voice start request."""
    turns: list[list[dict]] = []
    for entry in entries:
        if entry["msg"] == "voice assistant start request received":
            turns.append([])
        if turns:
            turns[-1].append(entry)
    return turns


def summarize_turn(entries: list[dict]) -> dict:
    """Pull the timing facts out of one turn's log entries."""
    turn: dict = {"started": entries[0]["t"], "llm_calls": [], "tools": [], "pieces": [], "direct": False}
    for entry in entries:
        msg = entry["msg"]
        if msg == "vad ended":
            turn.update(
                vad_at=entry["t"], vad_reason=entry["reason"], audio_ms=int(entry["audio_ms"]),
                speech_ms=int(entry["speech_ms"]), silent_ms=int(entry["silent_ms"]),
            )
        elif msg == "transcription received":
            turn["heard"] = entry["text"]
        elif msg == "no transcript received, ending the voice session":
            turn["no_transcript"] = True
        elif msg == "llm call":
            turn["llm_calls"].append(
                {"round": int(entry["round"]), "ms": int(entry["duration_ms"]), "tool_calls": int(entry["tool_calls"])}
            )
        elif msg == "executing tool":
            turn["tools"].append(entry["name"])
        elif msg == "speaking the tool result directly":
            turn["direct"] = True
        elif msg == "agent timing":
            turn.update(queue_ms=int(entry["queue_ms"]), think_ms=int(entry["think_ms"]))
        elif msg == "voice timing":
            turn.update(
                timing_at=entry["t"], stt_ms=int(entry["stt_ms"]), agent_ms=int(entry["agent_ms"]),
                tts_ms=int(entry["tts_ms"]), total_ms=int(entry["total_ms"]),
            )
        elif msg == "synthesized audio":
            turn["pieces"].append(int(entry["pcm_size"]) / 2 / int(entry["sample_rate"]))
        elif msg == "serving audio" and "serving_at" not in turn:
            turn["serving_at"] = entry["t"]
        elif msg == "audio fetched by device" and "fetched_ms" not in turn:
            turn["fetched_ms"] = int(entry["duration_ms"])
            turn["fetch_started_at"] = entry["t"] - dt.timedelta(milliseconds=turn["fetched_ms"])
        elif msg.startswith("media player idle") and "idle_at" not in turn:
            turn["idle_at"] = entry["t"]
        elif msg == "sending voice assistant end event to ESPHome":
            turn["end_at"] = entry["t"]

    if "serving_at" in turn and "vad_at" in turn:
        # From the end of the silence window until the first audio file is ready for the device.
        turn["ready_ms"] = round((turn["serving_at"] - turn["vad_at"]).total_seconds() * 1000)
    if "serving_at" in turn and "fetch_started_at" in turn:
        turn["fetch_wait_ms"] = round((turn["fetch_started_at"] - turn["serving_at"]).total_seconds() * 1000)
    turn["tts_audio_s"] = round(sum(turn["pieces"]), 2)
    if "timing_at" in turn and "idle_at" in turn:
        # Time from the TTS-end command to the player going idle, minus the audio's own length:
        # what the device spends fetching, decoding and settling.
        turn["playback_overhead_ms"] = round((turn["idle_at"] - turn["timing_at"]).total_seconds() * 1000
                                             - turn["tts_audio_s"] * 1000)
    return turn


def match_turns(questions: list[dict], turns: list[dict]) -> list[dict | None]:
    """Pair each question with the turn that heard it, in order (extra turns are skipped)."""
    matched: list[dict | None] = []
    position = 0
    for question in questions:
        best, best_score = None, 0.0
        for index in range(position, min(position + 3, len(turns))):
            heard = turns[index].get("heard", "")
            score = min(recall(question["text"], heard), recall(heard, question["text"])) if heard else 0.0
            if score > best_score:
                best, best_score, best_index = turns[index], score, index
        if best is not None and best_score >= 0.4:
            matched.append(best)
            position = best_index + 1
        else:
            matched.append(None)
    return matched


# --------------------------------------------------------------- audio matching


# The offsets in `asked` count from when ffmpeg was launched and capture starts a little later, so
# segments run slightly early against them. A reply ends at least --settle seconds before the next
# wake phrase, so this much slack cannot pull in a neighbouring turn.
SLACK_SECONDS = 1.0
MIN_REPLY_SECONDS = 0.3


def match_audio(asked: list[dict], segments: list[dict]) -> list[dict]:
    """Find, for each question, the segment where it was spoken and the segments holding the reply.

    `asked` gives, per question, when the wake phrase (`wake_s`) and the question (`question_s`)
    started, in seconds from the start of the recording. The question is the last segment that
    starts by then: the question itself, or the wake phrase when the two ran together in one
    segment. The reply is every sound of at least 0.3 s after it and before the next wake phrase; a
    long chunked reply can show up as several, and `replies` lists all of them. Pairing by time, not
    by words, keeps a misheard question, or a reply that sounds like the wake phrase ("Okay, nine
    degrees"), from shifting the pairing.
    """
    results = []
    for n, turn in enumerate(asked):
        found = {"question": None, "reply": None, "replies": []}
        end = asked[n + 1]["wake_s"] - SLACK_SECONDS if n + 1 < len(asked) else float("inf")
        spoken = [
            i for i, seg in enumerate(segments)
            if turn["wake_s"] - SLACK_SECONDS <= seg["start_s"] <= turn["question_s"] + SLACK_SECONDS
        ]
        if spoken:
            found["question"] = segments[spoken[-1]]
            found["replies"] = [
                seg for seg in segments[spoken[-1] + 1 :]
                if seg["start_s"] < end and seg["end_s"] - seg["start_s"] >= MIN_REPLY_SECONDS
            ]
            found["reply"] = found["replies"][0] if found["replies"] else None
        results.append(found)
    return results


# ------------------------------------------------------------------- host access


def ssh(host: str, command: str, check: bool = True) -> str:
    done = subprocess.run(["ssh", "-o", "BatchMode=yes", host, command], capture_output=True, text=True)
    if check and done.returncode != 0:
        raise RuntimeError(f"ssh failed: {done.stderr.strip()}")
    return done.stdout


def journal(host: str, since: str) -> list[dict]:
    text = ssh(host, f"journalctl --user -u ai-assistant-driver --no-pager -o cat --since '{since}'")
    return [entry for entry in map(parse_line, text.splitlines()) if entry]


def mac_volume() -> int:
    out = subprocess.run(["osascript", "-e", "output volume of (get volume settings)"], capture_output=True, text=True)
    return int(out.stdout.strip())


def set_mac_volume(level: int) -> None:
    subprocess.run(["osascript", "-e", f"set volume output volume {level}"], check=True)


def set_device_volume(address: str, level: float, restoring: bool = False) -> float | None:
    """Set the speaker volume over the ESPHome API; returns the previous level.

    Unless `restoring`, raises RuntimeError without changing anything when the device does not
    report its current volume, because that volume could not be put back after the run.
    """
    import asyncio

    import aioesphomeapi

    async def go() -> float:
        host, _, port = address.partition(":")
        client = aioesphomeapi.APIClient(host, int(port or 6053), None)
        await client.connect(login=True)
        try:
            entities, _ = await client.list_entities_services()
            key = next(e.key for e in entities if type(e).__name__ == "MediaPlayerInfo")
            states: list = []
            client.subscribe_states(lambda s: states.append(s) if type(s).__name__ == "MediaPlayerEntityState" else None)
            await asyncio.sleep(2)
            if not states and not restoring:
                raise RuntimeError(
                    f"the device at {address} sent no media player state within 2 s, so its volume "
                    "could not be restored afterwards; volume left unchanged"
                )
            previous = states[-1].volume if states else None
            client.media_player_command(key, volume=level)
            await asyncio.sleep(1.5)
            return previous
        finally:
            await client.disconnect()

    return asyncio.run(go())


def device_address(flag: str | None, settings: dict) -> str:
    """The device's host:port for --device-volume: the --device flag, else ESP_HOME_ADDRESS."""
    address = flag or settings.get("ESP_HOME_ADDRESS")
    if not address:
        raise SystemExit(
            "--device-volume needs the device's address: set ESP_HOME_ADDRESS in the daemon's "
            "config.env or pass --device host:port"
        )
    return address


def collect_settings(host: str) -> dict:
    pattern = "|".join(SETTING_KEYS)
    config = ssh(host, f"grep -E '^({pattern})=' ~/.config/ai-assistant-driver/config.env", check=False)
    settings = dict(line.split("=", 1) for line in config.splitlines() if "=" in line)
    settings["daemon_version"] = ssh(host, "~/.local/bin/ai-assistant-driver --version").strip()
    piper = ssh(host, "systemctl --user cat wyoming-piper | grep ExecStart", check=False)
    settings["piper_voice"] = (re.search(r"--voice (\S+)", piper) or [None, ""])[1]
    moonshine = ssh(host, "systemctl --user cat wyoming-moonshine | grep ExecStart", check=False)
    settings["stt_model"] = (re.search(r"--model (\S+)", moonshine) or [None, ""])[1]
    return settings


# ------------------------------------------------------------------- the run


def speak(voice: str, text: str) -> tuple[float, float]:
    started = time.time()
    subprocess.run(["say", "-v", voice, text], check=True)
    return started, time.time()


def run_questions(args, spec: dict, run_dir: Path, recording: Path) -> dict:
    host = args.host
    start_text = ssh(host, "date '+%Y-%m-%d %H:%M:%S'").strip()
    start_utc = dt.datetime.now(dt.timezone.utc)

    def count(pattern: str) -> int:
        return int(ssh(host, f"journalctl --user -u ai-assistant-driver --no-pager -o cat --since '{start_text}' | grep -c '{pattern}'", check=False).strip() or 0)

    ffmpeg = subprocess.Popen(
        ["ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "avfoundation", "-i", ":0",
         "-af", f"volume={args.mic_gain_db}dB,alimiter=limit=0.95", "-ac", "1", "-ar", "16000", str(recording)],
        stdin=subprocess.PIPE,
    )
    recording_started = time.time()
    time.sleep(1.5)

    asked = []
    seen: dict[str, dict] = {}
    try:
        for question in spec["questions"]:
            outcomes = count("voice timing") + count("no transcript received")
            ends = count("sending voice assistant end event to ESPHome")

            wake_at, _ = speak(spec["voice"], spec["wake_phrase"])
            time.sleep(0.8)
            said_at, said_until = speak(spec["voice"], question["text"])

            deadline = time.time() + args.turn_timeout
            while time.time() < deadline:
                if (count("voice timing") + count("no transcript received") > outcomes
                        and count("sending voice assistant end event to ESPHome") > ends):
                    break
                time.sleep(1.0)
            else:
                print(f"  question {question['id']}: no finished reply within {args.turn_timeout} s", file=sys.stderr)

            for message in history_since(host, start_utc):
                seen[message["timestamp"]] = message
            asked.append({
                "id": question["id"],
                "said_for_s": round(said_until - said_at, 2),
                "wake_s": round(wake_at - recording_started, 2),
                "question_s": round(said_at - recording_started, 2),
            })
            print(f"  question {question['id']:>2} done: {question['text']}")
            time.sleep(args.settle)
    finally:
        ffmpeg.communicate(b"q")

    return {"start_text": start_text, "start_utc": start_utc, "asked": asked, "history": sorted(seen.values(), key=lambda m: m["timestamp"])}


def history_since(host: str, start_utc: dt.datetime) -> list[dict]:
    """Messages stored since start_utc. The daemon later folds old messages into a summary, so
    run_questions reads this after every question and keeps the union."""
    text = ssh(host, f"cat {HISTORY_PATH}")
    messages = json.loads(text).get("messages", [])
    cutoff = start_utc - dt.timedelta(seconds=5)
    return [m for m in messages if dt.datetime.fromisoformat(m["timestamp"]) >= cutoff]


def analyze_recording(host: str, recording: Path) -> dict:
    remote = "/tmp/voice-benchmark"
    ssh(host, f"mkdir -p {remote}")
    subprocess.run(["scp", "-q", str(recording), str(HERE / "analyze_audio.py"), f"{host}:{remote}/"], check=True)
    out = ssh(host, f"cd {remote} && {MOONSHINE_PYTHON} analyze_audio.py {recording.name} 2>/dev/null")
    ssh(host, f"rm -rf {remote}", check=False)
    return json.loads(out)


# ------------------------------------------------------------------- results


def build_rows(spec: dict, run: dict, turns: list[dict | None], audio: list[dict], history: list[dict]) -> list[dict]:
    rows = []
    unused = list(history)
    for index, question in enumerate(spec["questions"]):
        turn, heard_audio = turns[index], audio[index]
        reply_text = ""
        if turn is not None:
            entry = next((m for m in unused if m["transcript"] == turn.get("heard")), None)
            if entry:
                unused.remove(entry)
                reply_text = entry["response"]
        row = {"id": question["id"], "kind": question["kind"], "question": question["text"], "reply_text": reply_text}
        if turn is None:
            row["status"] = "not heard by the daemon"
            rows.append(row)
            continue

        row["status"] = "ok"
        row["heard_as"] = turn.get("heard", "")
        row["heard_score"] = round(min(recall(question["text"], row["heard_as"]), recall(row["heard_as"], question["text"])), 2)
        row["tools"] = turn["tools"]
        row["direct"] = turn["direct"]
        for key in ("audio_ms", "speech_ms", "stt_ms", "agent_ms", "tts_ms", "total_ms", "ready_ms", "think_ms",
                    "playback_overhead_ms", "fetch_wait_ms"):
            row[key] = turn.get(key)
        row["llm_ms"] = [call["ms"] for call in turn["llm_calls"]]
        row["tts_audio_s"] = turn["tts_audio_s"]
        row["tts_pieces"] = len(turn["pieces"])
        row["fetch_ms"] = turn.get("fetched_ms")
        row["silent_ms"] = turn.get("silent_ms")

        question_seg, reply_seg = heard_audio["question"], heard_audio["reply"]
        if question_seg and reply_seg:
            replies = heard_audio["replies"]
            row["perceived_ms"] = round((reply_seg["start_s"] - question_seg["end_s"]) * 1000)
            row["recorded_reply_s"] = round(sum(r["end_s"] - r["start_s"] for r in replies), 2)
            row["reply_sounds"] = len(replies)
            row["longest_gap_s"] = round(max((b["start_s"] - a["end_s"] for a, b in zip(replies, replies[1:])), default=0), 2)
            row["recorded_reply_text"] = " ".join(r["text"] for r in replies)
            row["audio_match"] = round(recall(reply_text, row["recorded_reply_text"]), 2)
            row["reply_rms"] = max(r["rms"] for r in replies)
            row["reply_peak"] = max(r["peak"] for r in replies)
            row["device_ms"] = row["perceived_ms"] - turn.get("silent_ms", 0) - turn.get("ready_ms", 0)
            if row.get("fetch_wait_ms") is not None and row.get("fetch_ms") is not None:
                row["start_ms"] = row["device_ms"] - row["fetch_wait_ms"] - row["fetch_ms"]
        else:
            row["perceived_ms"] = None
            row["audio_match"] = None
        rows.append(row)
    return rows


def stats(values: list[float]) -> dict:
    values = sorted(v for v in values if v is not None)
    if not values:
        return {}
    p90 = values[min(len(values) - 1, round(0.9 * (len(values) - 1)))]
    return {"n": len(values), "min": min(values), "median": statistics.median(values), "p90": p90, "max": max(values)}


METRICS = ("stt_ms", "agent_ms", "tts_ms", "total_ms", "ready_ms", "fetch_wait_ms", "fetch_ms", "start_ms", "device_ms", "perceived_ms")


def render_report(spec: dict, settings: dict, rows: list[dict], summary: dict, run_info: dict) -> str:
    expect = spec["expectations"]
    lines = [
        f"# Voice benchmark: {spec['name']}",
        "",
        f"Run on {run_info['date']}. {len(rows)} questions, {sum(r['status'] == 'ok' for r in rows)} heard by the daemon.",
        "",
        "## Settings",
        "",
        *[f"- `{key}`: {value}" for key, value in settings.items()],
        f"- Mac output volume for `say`: {run_info['mac_volume']}; device speaker volume during the run: {run_info['device_volume']}",
        f"- Voice for the questions: {spec['voice']}; gain added to the recording: {run_info['mic_gain_db']} dB",
        "",
        "## What the columns mean",
        "",
        "- `stt`, `agent`, `tts`, `total`: the daemon's own `voice timing` line. `total` runs from the end of speech until the TTS-end command is sent.",
        "- `silence`: the end-of-speech pause the detector waits for (`VAD_MIN_SILENCE_MS`).",
        "- `ready`: from the end of the silence window until the daemon serves the first audio file to the device. It is the daemon's share and is the number to compare between settings.",
        "- `device`: `perceived` minus `silence` minus `ready`: everything between the daemon announcing the audio and the speaker making sound. `total` is not used here because with chunked speech playback starts before the TTS-end command. It splits into `wait` (until the device asks for the file), `fetch` (the download) and `start` (what remains: decoding and starting the speaker).",
        "- `perceived`: from the end of the spoken question to the first sound of the reply, measured on the recording.",
        "- `match`: how many of the reply's words the recording contains when transcribed again (1.00 means all).",
        "",
        "## Per question (milliseconds)",
        "",
        "| # | kind | stt | agent | tts | total | ready | device | perceived | reply audio (s) | match | path |",
        "|---|---|---|---|---|---|---|---|---|---|---|---|",
    ]
    for row in rows:
        if row["status"] != "ok":
            lines.append(f"| {row['id']} | {row['kind']} | not heard | | | | | | | | | |")
            continue
        path = "direct tool" if row["direct"] else ("tool + model" if row["tools"] else "model")
        lines.append(
            f"| {row['id']} | {row['kind']} | {row['stt_ms']} | {row['agent_ms']} | {row['tts_ms']} | {row['total_ms']} | "
            f"{row.get('ready_ms', '')} | {row.get('device_ms', '')} | {row.get('perceived_ms', '')} | {row['tts_audio_s']} / {row.get('recorded_reply_s', '')} | "
            f"{row.get('audio_match', '')} | {path} |"
        )

    lines += ["", "## Summary (milliseconds)", "", "| metric | n | min | median | p90 | max | target | within target |", "|---|---|---|---|---|---|---|---|"]
    for metric in METRICS:
        s = summary[metric]
        if not s:
            continue
        target = expect.get(metric)
        within = sum(1 for r in rows if r.get(metric) is not None and r[metric] <= target) if target else ""
        lines.append(f"| {metric} | {s['n']} | {s['min']:.0f} | {s['median']:.0f} | {s['p90']:.0f} | {s['max']:.0f} | {target or ''} | {within}/{s['n']} |")

    heard = [r for r in rows if r["status"] == "ok"]
    lines += [
        "",
        "## What the device understood",
        "",
        f"The questions are synthetic speech played to the device from a laptop, so a misheard word is expected sometimes. {sum(r['heard_score'] >= 0.99 for r in heard)} of {len(heard)} were transcribed exactly.",
        "",
        "| # | question | transcribed by the daemon | match |",
        "|---|---|---|---|",
        *[f"| {r['id']} | {r['question']} | {r['heard_as']} | {r['heard_score']} |" for r in heard],
        "",
        "## Device share of the delay (milliseconds)",
        "",
        "| # | wait for the file request | download | decode and start | device total |",
        "|---|---|---|---|---|",
        *[f"| {r['id']} | {r.get('fetch_wait_ms', '')} | {r.get('fetch_ms', '')} | {r.get('start_ms', '')} | {r.get('device_ms', '')} |" for r in heard],
    ]

    ok = [r for r in rows if r.get("audio_match") is not None]
    lines += [
        "",
        "## Audio check",
        "",
        f"- Replies found on the recording: {len(ok)} of {len(rows)}.",
        f"- Replies whose words are at least 70% present after transcribing the recording: {sum(r['audio_match'] >= 0.7 for r in ok)} of {len(ok)}.",
        "",
        "| # | reply text (from the history) | transcribed from the recording | match | sounds | longest gap (s) | rms | peak |",
        "|---|---|---|---|---|---|---|---|",
    ]
    for row in ok:
        lines.append(f"| {row['id']} | {row['reply_text']} | {row['recorded_reply_text']} | {row['audio_match']} | {row['reply_sounds']} | {row['longest_gap_s']} | {row['reply_rms']} | {row['reply_peak']} |")

    return "\n".join(lines) + "\n"


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--questions", type=Path, default=HERE / "questions.json")
    parser.add_argument("--host", default=DEFAULT_HOST, help="ssh target that runs the daemon")
    parser.add_argument("--rerender", action="store_true", help="rebuild the Markdown report and the match scores from an existing <name>.json, without running anything")
    parser.add_argument("--name", required=True, help="short name for this run, used in the output file names")
    parser.add_argument("--out", type=Path, default=HERE.parent.parent / "docs" / "benchmarks")
    parser.add_argument("--mac-volume", type=int, default=55)
    parser.add_argument("--mic-gain-db", type=float, default=0, help="gain added to the recording so a quiet reply can be read (default 0)")
    parser.add_argument("--device", default=None, help="device host:port for --device-volume")
    parser.add_argument("--device-volume", type=float, default=None, help="set the device speaker volume (0-1) for the run, then restore it")
    parser.add_argument("--turn-timeout", type=float, default=60)
    parser.add_argument("--settle", type=float, default=3, help="seconds of quiet after each reply")
    parser.add_argument("--keep-audio", action="store_true", help="keep the room recording (it is deleted by default)")
    args = parser.parse_args()

    spec = json.loads(args.questions.read_text())
    args.out.mkdir(parents=True, exist_ok=True)
    if args.rerender:
        data = json.loads((args.out / f"{args.name}.json").read_text())
        for row in data["rows"]:
            if row.get("recorded_reply_text") is not None:
                row["audio_match"] = round(recall(row["reply_text"], row["recorded_reply_text"]), 2)
        data["summary"] = {metric: stats([r.get(metric) for r in data["rows"]]) for metric in METRICS}
        (args.out / f"{args.name}.json").write_text(json.dumps(data, indent=1, default=str))
        (args.out / f"{args.name}.md").write_text(render_report(spec, data["settings"], data["rows"], data["summary"], data["run"]))
        print(f"rebuilt {args.out / (args.name + '.md')}")
        return

    recording = args.out / f"{args.name}.wav"

    settings = collect_settings(args.host)
    original_mac = mac_volume()
    original_device = None
    address = device_address(args.device, settings) if args.device_volume is not None else None
    try:
        if args.device_volume is not None:
            original_device = set_device_volume(address, args.device_volume)
        set_mac_volume(args.mac_volume)

        print(f"running {len(spec['questions'])} questions")
        run = run_questions(args, spec, args.out, recording)
    finally:
        set_mac_volume(original_mac)
        if original_device is not None:
            set_device_volume(address, original_device, restoring=True)

    entries = journal(args.host, run["start_text"])
    turns = [summarize_turn(t) for t in split_turns(entries)]
    matched = match_turns(spec["questions"], turns)
    history = run["history"]
    analysis = analyze_recording(args.host, recording)
    audio = match_audio(run["asked"], analysis["segments"])

    rows = build_rows(spec, run, matched, audio, history)
    summary = {metric: stats([r.get(metric) for r in rows]) for metric in METRICS}
    run_info = {
        "date": dt.date.today().isoformat(),
        "mac_volume": args.mac_volume,
        "device_volume": args.device_volume if args.device_volume is not None else "unchanged",
        "mic_gain_db": args.mic_gain_db,
    }

    (args.out / f"{args.name}.json").write_text(json.dumps(
        {"run": run_info, "settings": settings, "questions": spec["name"], "rows": rows, "summary": summary,
         "segments": analysis["segments"]}, indent=1, default=str))
    (args.out / f"{args.name}.md").write_text(render_report(spec, settings, rows, summary, run_info))

    if not args.keep_audio:
        recording.unlink(missing_ok=True)
    print(f"wrote {args.out / (args.name + '.md')} and .json")


if __name__ == "__main__":
    main()
