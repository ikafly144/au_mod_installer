#!/bin/sh
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
PROJECT_DIR="$REPO_ROOT/patchers/profile-isolation"
CSPROJ="$PROJECT_DIR/ProfileIsolationPatcher.csproj"
CONFIG="${PROFILE_ISOLATION_CONFIG:-Release}"
OUT_PATH="${1:-$REPO_ROOT/client/bundled/profileisolation/ProfileIsolationPatcher.dll}"

resolve_abs_path() {
    case "$1" in
        /*) printf '%s' "$1" ;;
        *) printf '%s/%s' "$PWD" "$1" ;;
    esac
}
OUT_PATH=$(resolve_abs_path "$OUT_PATH")

if [ ! -f "$CSPROJ" ]; then
    echo "error: ProfileIsolationPatcher.csproj not found: $CSPROJ" >&2
    exit 1
fi

export DOTNET_NOLOGO=true
export DOTNET_CLI_TELEMETRY_OPTOUT=true
export DOTNET_ROLL_FORWARD=LatestMajor

cd "$PROJECT_DIR"
dotnet restore "$CSPROJ" --nologo
dotnet build "$CSPROJ" --configuration "$CONFIG" --no-restore --nologo -v minimal

BUILT_DLL="$PROJECT_DIR/bin/$CONFIG/net6.0/ProfileIsolationPatcher.dll"
if [ ! -s "$BUILT_DLL" ]; then
    echo "error: built ProfileIsolationPatcher.dll not found or empty: $BUILT_DLL" >&2
    exit 1
fi

mkdir -p "$(dirname -- "$OUT_PATH")"
cp "$BUILT_DLL" "$OUT_PATH"
SIZE=$(wc -c < "$OUT_PATH" | tr -d ' ')
SHA=$(sha256sum "$OUT_PATH" | awk '{print $1}')
echo "Bundled ProfileIsolationPatcher.dll written: $OUT_PATH ($SIZE bytes, sha256=$SHA)"
