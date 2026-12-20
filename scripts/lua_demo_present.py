#!/usr/bin/env python3
"""Builds the Lua demo presentation (tmp/e2e-lua-demo/lua-demo-presentation.mp4)
from the Playwright video, tmp/e2e-lua-demo/timeline.json and the voice files
the spec synthesized. Same card design as the browser-e2e-video skill (1920x1080,
title card, a card before each segment, the clip under a label, a summary card),
plus a voice track: card narration at 0.7 s, clip cues at the time they were
spoken during the run. Cards last as long as their narration. Needs ffmpeg."""
import json
import os
import subprocess
import sys
import tempfile

W, H, FPS = 1920, 1080, 30
FONT = "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf"
BOLD = "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf"
BG, KICKER, BAR = "0x0f172a", "0x93c5fd", "0x3b82f6"
MARGIN, LABEL, FOOTER, FADE, HOLD = 24, 58, 50, 0.4, 1.2
VIDEO = ["-c:v", "libx264", "-preset", "medium", "-crf", "20", "-pix_fmt", "yuv420p", "-r", str(FPS),
         "-video_track_timescale", "15360"]
AUDIO = ["-c:a", "aac", "-b:a", "128k", "-ar", "48000", "-ac", "1"]


def ffmpeg(*args):
    subprocess.run(["ffmpeg", "-loglevel", "error", "-y", *args], check=True)


def duration(path):
    out = subprocess.run(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path],
                         check=True, capture_output=True, text=True).stdout
    return float(out.strip())


class Builder:
    def __init__(self, tmp):
        self.tmp, self.n, self.texts = tmp, 0, 0

    def part(self):
        self.n += 1
        return os.path.join(self.tmp, f"part-{self.n:03d}.mp4")

    def text(self, s, font, size, color):
        self.texts += 1
        f = os.path.join(self.tmp, f"t{self.texts}.txt")
        with open(f, "w") as fh:
            fh.write(s)
        return f"drawtext=fontfile={font}:textfile={f}:expansion=none:fontsize={size}:fontcolor={color}"

    @staticmethod
    def wrap(s, width):
        lines = [""]
        for word in s.split():
            if not lines[-1]:
                lines[-1] = word
            elif len(lines[-1]) + 1 + len(word) <= width:
                lines[-1] += " " + word
            else:
                lines.append(word)
        return [l for l in lines if l]

    @staticmethod
    def fade(seconds):
        return f"fade=t=in:st=0:d={FADE},fade=t=out:st={seconds - FADE:.2f}:d={FADE}"

    def audio_args(self, cues, seconds):
        """Inputs and filter for a voice track: cues = [(offset, wav)]."""
        if not cues:
            return ["-f", "lavfi", "-t", f"{seconds:.3f}", "-i", "anullsrc=r=48000:cl=mono"], None
        inputs, graph = [], []
        for i, (t, wav) in enumerate(cues):
            inputs += ["-i", wav]
            graph.append(f"[{{n{i}}}:a]aresample=48000,adelay={max(0, int(t * 1000))}:all=1[a{i}]")
        graph.append("".join(f"[a{i}]" for i in range(len(cues))) +
                     f"amix=inputs={len(cues)}:normalize=0:dropout_transition=0,apad=whole_dur={seconds:.3f}[aout]")
        return inputs, graph

    def card(self, kicker, title, lines, voice):
        rows = []
        if kicker:
            rows.append((BOLD, 34, KICKER, kicker, 58))
        for l in self.wrap(title, 36)[:2]:
            rows.append((BOLD, 64, "white", l, 80))
        rows.append("bar")
        for line in lines:
            for l in self.wrap(line, 66):
                rows.append((FONT, 38, "0xe5e7eb", l, 60))
        y = (H - sum(50 if r == "bar" else r[4] for r in rows)) // 2
        filters = []
        for r in rows:
            if r == "bar":
                filters.append(f"drawbox=x=140:y={y + 14}:w=160:h=6:color={BAR}:t=fill")
                y += 50
            else:
                font, size, color, s, adv = r
                filters.append(f"{self.text(s, font, size, color)}:x=140:y={y}")
                y += adv
        base = min(max(2.0 + len(title + "".join(lines)) / 18.0, 4.0), 9.0)
        seconds = round(max(base, duration(voice) + 1.8 if voice else 0), 1)
        out = self.part()
        ain, agraph = self.audio_args([(0.7, voice)] if voice else [], seconds)
        graph = [f"[0:v]{','.join(filters + [self.fade(seconds)])}[vout]"]
        if agraph:
            graph += [g.replace("{n0}", "1") for g in agraph]
        ffmpeg("-f", "lavfi", "-i", f"color=c={BG}:s={W}x{H}:r={FPS}:d={seconds}", *ain,
               "-filter_complex", ";".join(graph), "-map", "[vout]", "-map", "[aout]" if agraph else "1:a",
               *VIDEO, *AUDIO, "-t", f"{seconds:.3f}", out)
        return out

    def clip(self, video, start, end, label, cues):
        length = end - start
        total = length + HOLD
        # The recording (1440x900) under its label, centred in the frame.
        fit_h = H - MARGIN - FOOTER - LABEL
        aspect = 1440 / 900
        w = int(min(W - 2 * MARGIN, fit_h * aspect)) // 2 * 2
        h = int(w / aspect) // 2 * 2
        x = (W - w) // 2
        y = MARGIN + (H - MARGIN - FOOTER - (LABEL + h)) // 2 + LABEL
        v = [f"[0:v]fps={FPS},scale={w}:{h},setsar=1[p]",
             f"color=c={BG}:s={W}x{H}:r={FPS}:d={total:.3f}[bg]",
             f"[bg][p]overlay={x}:{y}:eof_action=repeat,"
             f"drawbox=x={x - 2}:y={y - 2}:w={w + 4}:h={h + 4}:color=0x334155:t=2,"
             f"{self.text(label, BOLD, 30, 'white')}:box=1:boxcolor=0x1e40af@0.95:boxborderw=10:x={x}+({w}-tw)/2:y={y - LABEL + 12},"
             f"{self.text('реальное время', FONT, 26, '0x94a3b8')}:x=w-tw-{MARGIN + 8}:y=h-{FOOTER - 10},"
             f"{self.fade(total)}[vout]"]
        ain, agraph = self.audio_args([(c["t"] - start, c["file"]) for c in cues], total)
        if agraph:
            agraph = [g.replace(f"{{n{i}}}", str(i + 1)) for i, g in enumerate(agraph[:-1])] + [agraph[-1]]
        out = self.part()
        ffmpeg("-ss", f"{start:.3f}", "-t", f"{length:.3f}", "-i", video, *ain,
               "-filter_complex", ";".join(v + (agraph or [])), "-map", "[vout]", "-map", "[aout]" if agraph else "1:a",
               *VIDEO, *AUDIO, "-t", f"{total:.3f}", out)
        return out


def sync_offset(video, sync_at):
    """Video time minus test time, from the magenta flash the spec shows at
    test time `sync_at` (it is on screen from 150 ms before that)."""
    rate = 50
    raw = subprocess.run(["ffmpeg", "-loglevel", "error", "-t", "30", "-i", video, "-vf", f"fps={rate},scale=1:1",
                          "-f", "rawvideo", "-pix_fmt", "rgb24", "-"], check=True, capture_output=True).stdout
    for i in range(0, len(raw) - 2, 3):
        r, g, b = raw[i], raw[i + 1], raw[i + 2]
        if r > 200 and g < 70 and b > 200:
            seen = i / 3 / rate
            return seen + 0.15 - sync_at
    raise SystemExit("sync flash not found in the video")


def main():
    out_dir = sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(__file__), "..", "tmp", "e2e-lua-demo")
    tl = json.load(open(os.path.join(out_dir, "timeline.json")))
    video = tl["video"]
    offset = sync_offset(video, tl.get("sync", -1)) if tl.get("sync", -1) >= 0 else duration(video) - tl["closedAt"]
    output = os.path.join(out_dir, "lua-demo-presentation.mp4")
    with tempfile.TemporaryDirectory(prefix="lua-present-") as tmp:
        b = Builder(tmp)
        t = tl["title"]
        parts = [b.card(t.get("kicker"), t["title"], t["lines"], t["voiceFile"])]
        for s in tl["segments"]:
            parts.append(b.card(s.get("kicker"), s["title"], s["lines"], s["voiceFile"]))
            cues = [{"t": c["t"] + offset, "file": c["file"]} for c in s["cues"]]
            parts.append(b.clip(video, s["start"] + offset, s["end"] + offset, s["label"], cues))
        sm = tl["summary"]
        parts.append(b.card(sm.get("kicker"), sm["title"], sm["lines"], sm["voiceFile"]))
        lst = os.path.join(tmp, "parts.txt")
        with open(lst, "w") as fh:
            fh.writelines(f"file '{p}'\n" for p in parts)
        ffmpeg("-f", "concat", "-safe", "0", "-i", lst, "-c", "copy", "-movflags", "+faststart", output)
    print(f"{output} ({duration(output):.1f}s)")


if __name__ == "__main__":
    main()
