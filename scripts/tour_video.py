#!/usr/bin/env python3
"""Render the product tour from the interface into a directory, in landscape and portrait, each in light and dark.

Each render is H.264 and AV1 HLS video with a poster, or a draft. e2e/product-tour.spec.ts holds the story and
e2e/tour.ts the camera, cursor, captions, and phone. Fonts and the browser build change pixels, so render in the
development container.
"""

import argparse
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile

ROOT = pathlib.Path(__file__).resolve().parent.parent
SPEC = "e2e/product-tour.spec.ts"
# Label the color space, which a player would otherwise have to guess.
COLOR_FILTER = (
    "scale=out_color_matrix=bt709:out_range=tv,format=yuv420p,"
    "setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709:range=tv"
)
# Cloudflare's static assets serve no byte ranges. Without them, Safari does not play an MP4 file and Chrome cannot
# seek in one, but both fetch whole HLS segments. Safari gets H.264 because it plays AV1 only on hardware that decodes
# it. Other browsers get the smaller AV1; the website plays it through hls.js in browsers without HLS, such as Firefox.
# lp=4 halves the memory of the AV1 encoder, to about 3 GB, at the same speed and size.
ENCODERS = {
    "h264.m3u8": ("-c:v", "libx264", "-crf", "28", "-preset", "slow", "-tune", "animation"),
    "av1.m3u8": ("-c:v", "libsvtav1", "-crf", "45", "-preset", "4", "-g", "180", "-svtav1-params", "lp=4"),
}
DRAFT_ENCODERS = {"draft.mp4": ("-c:v", "libx264", "-crf", "23", "-preset", "ultrafast")}


def encode(frames: pathlib.Path, output: pathlib.Path, frame_rate: int, encoder: tuple[str, ...]) -> None:
    """Encode the numbered frames as a silent video, in the container that the output's extension names."""
    container: tuple[str, ...] = ()
    if output.suffix == ".m3u8":
        container = (
            *("-hls_playlist_type", "vod", "-hls_time", "6", "-hls_segment_type", "fmp4"),
            *("-hls_fmp4_init_filename", f"{output.stem}-init.mp4"),
            *("-hls_segment_filename", str(output.with_name(f"{output.stem}-%d.m4s"))),
        )
    subprocess.run(
        [
            *("ffmpeg", "-v", "error", "-framerate", str(frame_rate), "-i", str(frames / "frame-%05d.png")),
            *("-vf", COLOR_FILTER, *encoder, *container, str(output)),
        ],
        check=True,
    )


def render(frames: pathlib.Path, results: pathlib.Path, draft: bool, frame_rate: int) -> None:
    """Write the frames of every layout and theme to frames/<layout>/<theme>."""
    subprocess.run(
        ["pnpm", "exec", "playwright", "test", SPEC, "--output", str(results), "--reporter=line"],
        cwd=ROOT,
        # playwright.config.ts skips the tour without a directory; a draft has fewer and smaller frames.
        env={
            **os.environ,
            "MDDB_TOUR_DIR": str(frames),
            "MDDB_TOUR_DRAFT": "1" if draft else "0",
            "MDDB_TOUR_FRAME_RATE": str(frame_rate),
        },
        check=True,
    )


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("directory", type=pathlib.Path, help="existing directory that receives the files")
    parser.add_argument("--draft", action="store_true", help="render only small previews, tour-*-draft.mp4")
    args = parser.parse_args()
    if not args.directory.is_dir():
        parser.error(f"not a directory: {args.directory}")
    if shutil.which("ffmpeg") is None:
        print("tour_video: ffmpeg is required", file=sys.stderr)
        return 1
    encoders, frame_rate = (DRAFT_ENCODERS, 15) if args.draft else (ENCODERS, 30)
    with tempfile.TemporaryDirectory(prefix="mddb-tour-") as tmp:
        work = pathlib.Path(tmp)
        output = work / "videos"
        output.mkdir()
        try:
            subprocess.run(["make", "--silent", "frontend-build"], cwd=ROOT, check=True)
            render(work / "frames", work / "results", args.draft, frame_rate)
            # One at a time: each encoder takes gigabytes of memory.
            for frames in sorted((work / "frames").glob("*/*")):
                name = f"tour-{frames.parent.name}-{frames.name}"
                for suffix, encoder in encoders.items():
                    encode(frames, output / f"{name}-{suffix}", frame_rate, encoder)
                if not args.draft:
                    subprocess.run(
                        ["ffmpeg", "-v", "error", "-i", str(frames / "frame-00000.png"), "-lossless", "1"]
                        + [str(output / f"{name}-poster.webp")],
                        check=True,
                    )
        except subprocess.CalledProcessError as error:
            print(f"tour_video: {error}", file=sys.stderr)
            return 1
        if not args.draft:
            # A shorter tour has fewer HLS segments; the website would keep serving the extra ones.
            for segment in args.directory.glob("tour-*.m4s"):
                segment.unlink()
        for path in sorted(output.iterdir()):
            shutil.copyfile(path, args.directory / path.name)
            print(f"{args.directory / path.name}: {path.stat().st_size // 1024} KiB")
    return 0


if __name__ == "__main__":
    sys.exit(main())
