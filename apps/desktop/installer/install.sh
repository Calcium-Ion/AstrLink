#!/bin/sh
# Download the latest stable archive and verify the published SHA-256.
set -eu
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) platform=darwin-arm64 ;;
  Darwin-x86_64) platform=darwin-amd64 ;;
  Linux-x86_64) platform=linux-amd64 ;;
  *) echo "Unsupported AstrLink platform" >&2; exit 1 ;;
esac
base=https://github.com/Calcium-Ion/AstrLink/releases/latest/download
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl -fsSL "$base/SHA256SUMS" -o "$work/sums"
file=$(awk -v target="$platform" '$2 ~ ("^astrlink-[0-9A-Za-z.+_-]+-" target "\\.tar\\.gz$") {print $2; exit}' "$work/sums")
[ -n "$file" ] || { echo "No archive for $platform" >&2; exit 1; }
curl -fsSL "$base/$file" -o "$work/$file"
(
  cd "$work"
  awk -v file="$file" '$2 == file {print}' sums > check
  if command -v sha256sum >/dev/null; then sha256sum -c check; else shasum -a 256 -c check; fi
)
mkdir "$work/app"
tar -xzf "$work/$file" -C "$work/app"
if [ "$platform" != linux-amd64 ]; then
  app="$work/app/AstrLink.app"
  /usr/bin/codesign --verify --strict -R '=anchor apple generic and identifier "com.astrlink.desktop" and certificate leaf[subject.OU] = "7XWQYGN832"' "$app"
  mkdir -p "$HOME/Applications"
  dest="$HOME/Applications/AstrLink.app"
  /usr/bin/ditto "$app" "$work/new.app"
  if [ -d "$dest" ]; then mv "$dest" "$work/old.app"; fi
  if ! mv "$work/new.app" "$dest"; then
    [ ! -d "$work/old.app" ] || mv "$work/old.app" "$dest"
    exit 1
  fi
else
  data=${XDG_DATA_HOME:-$HOME/.local/share}
  dest="$HOME/.local/opt/astrlink"
  mkdir -p "$dest" "$HOME/.local/bin" "$data/applications"
  cp -R "$work/app/." "$dest/"
  ln -sf "$dest/astrlink-launch" "$HOME/.local/bin/astrlink"
  awk -v dir="$dest" '/^Exec=/ {print "Exec=\"" dir "/astrlink-launch\" %U";next} /^Icon=/ {print "Icon=" dir "/astrlink.png";next} {print}' \
    "$dest/astrlink.desktop" > "$data/applications/astrlink.desktop"
  if command -v update-desktop-database >/dev/null; then update-desktop-database "$data/applications"; fi
fi
echo "Installed $dest"
