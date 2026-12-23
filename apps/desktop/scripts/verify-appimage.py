#!/usr/bin/env python3
"""Start the AppImage headless and check that it runs from the image.

The app has to run with APPIMAGE naming the file, which its updater
replaces, and the image's WebKitGTK has to start its own helper processes.
Run it where WebKitGTK is not installed, under Xvfb, after extracting the
image to --appdir (`<AppImage> --appimage-extract`).
"""

import argparse
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import tempfile
import time


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def check_libraries(appdir, logs):
    """Every library in the image resolves, from the image or the system."""
    env = dict(os.environ, LD_LIBRARY_PATH=":".join(
        str(appdir / d) for d in ("usr/lib/astrlink/nsgo-gtk/lib", "usr/lib")))
    missing = []
    report = []
    for path in sorted((appdir / "usr/lib").rglob("*")):
        if not path.is_file() or path.is_symlink() or (appdir / "usr/lib/astrlink") in path.parents:
            continue
        with path.open("rb") as file:
            if file.read(4) != b"\x7fELF":
                continue
        result = subprocess.run(["ldd", str(path)], capture_output=True, text=True, env=env, timeout=30)
        report.append(f"{path.relative_to(appdir)}\n{result.stdout}{result.stderr}")
        missing += [f"{path.relative_to(appdir)}: {line.strip()}"
                    for line in (result.stdout + result.stderr).splitlines() if "not found" in line]
    (logs / "appimage-ldd.log").write_text("\n".join(report))
    require(not missing, "Unresolved libraries in the AppImage:\n" + "\n".join(missing))


def processes():
    for entry in Path("/proc").iterdir():
        if entry.name.isdigit():
            try:
                yield int(entry.name), os.readlink(entry / "exe"), entry
            except OSError:
                continue


def environment(proc):
    data = (proc / "environ").read_bytes().decode(errors="replace")
    return dict(item.split("=", 1) for item in data.split("\0") if "=" in item)


def check_start(appimage, logs, timeout, installed, helper_dir):
    """The app runs from the image, with its helper processes and Core."""
    home = Path(tempfile.mkdtemp(prefix="astrlink-appimage-home-"))
    runtime = home / "runtime"
    runtime.mkdir(mode=0o700)
    env = {
        "PATH": os.environ["PATH"],
        "HOME": str(home),
        "XDG_RUNTIME_DIR": str(runtime),
        "LANG": "C.UTF-8",
        # Containers have no FUSE: the runtime extracts the image instead
        # of mounting it, and sets APPIMAGE and APPDIR the same way.
        "APPIMAGE_EXTRACT_AND_RUN": "1",
        # Not ASTRLINK_CI_NO_REMOTE_MODELS: with it Core refuses to start
        # the way the app starts it. Starting downloads no model.
        "ASTRLINK_CI_SYNTHETIC_MODELS_ONLY": "1",
    }
    found = {}
    binary = installed / "astrlink-launch" if installed else appimage
    bundle = None
    webkit = None
    gtk_loaded = False
    with (logs / "appimage.stdout.log").open("wb") as stdout, (
        logs / "appimage.stderr.log"
    ).open("wb") as stderr:
        process = subprocess.Popen(
            ["dbus-run-session", "--", "xvfb-run", "-a", "-s", "-screen 0 1280x720x24", str(binary)],
            stdin=subprocess.DEVNULL, stdout=stdout, stderr=stderr, env=env,
            start_new_session=True,
        )
        try:
            deadline = time.monotonic() + timeout
            while time.monotonic() < deadline and (len(found) < 4 or not gtk_loaded):
                require(process.poll() is None,
                        f"The AppImage exited with {process.returncode} (see appimage.stderr.log)")
                for pid, exe, proc in processes():
                    if "app" not in found and exe.endswith("/astrlink"):
                        values = environment(proc)
                        if installed:
                            require(exe == str(installed / "astrlink"), f"Unexpected host {exe}")
                            bundle = installed
                            webkit = helper_dir
                        else:
                            appdir = Path(values.get("APPDIR", ""))
                            require(values.get("APPIMAGE") == str(appimage), "Incorrect APPIMAGE")
                            bundle = appdir / "usr/lib/astrlink"
                            webkit = appdir / helper_dir.relative_to("/")
                            require(exe == str(bundle / "astrlink"), f"Host outside APPDIR: {exe}")
                            require(os.readlink(proc / "cwd") == str(appdir / "usr"),
                                    "WebKit helper directory is not relative to usr")
                        require(values.get("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS") != "1",
                                "WebKit sandbox was disabled")
                        found["app"] = (pid, exe)
                    if not bundle:
                        continue
                    if pid == found["app"][0] and not gtk_loaded:
                        maps = (proc / "maps").read_text()
                        gtk_loaded = str(bundle / "nsgo-gtk/lib/libgtk-4.so.1") in maps
                        if gtk_loaded:
                            (logs / "host-libraries.txt").write_text(maps)
                    for name, path in (
                        ("WebKitWebProcess", webkit / "WebKitWebProcess"),
                        ("WebKitNetworkProcess", webkit / "WebKitNetworkProcess"),
                        ("astrlink-core", bundle / "bin/astrlink-core"),
                    ):
                        if exe == str(path):
                            if name == "astrlink-core":
                                require("nsgo-gtk" not in environment(proc).get("LD_LIBRARY_PATH", ""),
                                        "Core inherited GTK loader settings")
                            found.setdefault(name, (pid, exe))
                time.sleep(0.5)
        finally:
            (logs / "appimage-processes.txt").write_text(
                "".join(f"{name} {pid} {exe}\n" for name, (pid, exe) in sorted(found.items())))
            try:
                os.killpg(process.pid, signal.SIGTERM)
                process.wait(timeout=15)
            except ProcessLookupError:
                process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                os.killpg(process.pid, signal.SIGKILL)
                process.wait(timeout=15)
            shutil.rmtree(home, ignore_errors=True)
    require(gtk_loaded, "Debian 12 did not load the GTK 4.14 compatibility runtime")
    require(len(found) == 4,
            f"Within {timeout} seconds the desktop started only {sorted(found)} "
            "of the app, WebKitWebProcess, WebKitNetworkProcess and astrlink-core")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--appimage", type=Path)
    source.add_argument("--installed", type=Path)
    parser.add_argument("--appdir", type=Path,
                        help="the image extracted, squashfs-root")
    parser.add_argument("--logs", type=Path, required=True)
    parser.add_argument("--timeout", type=int, default=120)
    args = parser.parse_args()
    args.logs.mkdir(parents=True, exist_ok=True)
    if args.installed:
        files = subprocess.check_output(["dpkg-query", "-L", "libwebkitgtk-6.0-4"], text=True)
        helper = next(Path(line).parent for line in files.splitlines()
                      if line.endswith("/WebKitWebProcess"))
        check_start(None, args.logs, args.timeout, args.installed.resolve(), helper)
    else:
        require(args.appdir, "--appdir is required for an AppImage")
        check_libraries(args.appdir.resolve(), args.logs)
        manifest = json.loads((args.appdir / "webkit-helpers.json").read_text())
        check_start(args.appimage.resolve(), args.logs, args.timeout, None, Path(manifest["directory"]))
    print("Verified GTK 4.14, WebKitGTK 6 helpers and Core")


if __name__ == "__main__":
    main()
