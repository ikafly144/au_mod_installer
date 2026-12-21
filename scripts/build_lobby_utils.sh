#!/bin/sh
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
SUBMODULE_DIR="$REPO_ROOT/lobby-utils"
CSPROJ="$SUBMODULE_DIR/LobbyUtils.csproj"
SLN="$SUBMODULE_DIR/lobby-utils.sln"
CONFIG="${LOBBY_UTILS_CONFIG:-Release}"
OUT_PATH="${1:-$REPO_ROOT/client/bundled/lobbyutils/LobbyUtils.dll}"
LIBS_DIR="${LOBBY_UTILS_LIBS_DIR:-$SUBMODULE_DIR/.amongus-libs}"

resolve_abs_path() {
    case "$1" in
        /*) printf '%s' "$1" ;;
        *) printf '%s/%s' "$PWD" "$1" ;;
    esac
}
OUT_PATH=$(resolve_abs_path "$OUT_PATH")
LIBS_DIR=$(resolve_abs_path "$LIBS_DIR")

if [ ! -f "$CSPROJ" ]; then
    echo "error: LobbyUtils.csproj not found: $CSPROJ" >&2
    exit 1
fi

GAME_LIBS_VERSION=$(sed -n 's/.*Include="AmongUs\.GameLibs\.Steam"[[:space:]]*Version="\([^"]*\)".*/\1/p' "$CSPROJ" | head -n 1)
if [ -z "$GAME_LIBS_VERSION" ]; then
    echo "error: could not parse AmongUs.GameLibs.Steam version from $CSPROJ" >&2
    exit 1
fi

export DOTNET_NOLOGO=true
export DOTNET_CLI_TELEMETRY_OPTOUT=true
export DOTNET_ROLL_FORWARD=LatestMajor

CORE_DIR="$LIBS_DIR/core"
INTEROP_DIR="$LIBS_DIR/interop"
STAMP_FILE="$LIBS_DIR/.interop-version"
NEED_INTEROP=1

if [ -d "$CORE_DIR" ] && [ -d "$INTEROP_DIR" ]; then
    CORE_COUNT=$(find "$CORE_DIR" -maxdepth 1 -type f -name '*.dll' | wc -l | tr -d ' ')
    INTEROP_COUNT=$(find "$INTEROP_DIR" -maxdepth 1 -type f -name '*.dll' | wc -l | tr -d ' ')
    if [ "$CORE_COUNT" -ge 5 ] && [ "$INTEROP_COUNT" -gt 0 ]; then
        if [ -f "$STAMP_FILE" ]; then
            CURRENT_STAMP=$(tr -d '\r\n' < "$STAMP_FILE")
            if [ "$CURRENT_STAMP" = "$GAME_LIBS_VERSION" ]; then
                NEED_INTEROP=0
            fi
        elif [ -z "${LOBBY_UTILS_LIBS_DIR:-}" ]; then
            # Reuse existing pre-populated local .amongus-libs directory without forcing regeneration.
            NEED_INTEROP=0
        fi
    fi
fi

cd "$SUBMODULE_DIR"
env -u AmongUs -u AmongUsBuild dotnet restore "$SLN" --nologo

if [ "$NEED_INTEROP" -eq 1 ]; then
    echo "Generating lobby-utils interop libs for AmongUs.GameLibs.Steam $GAME_LIBS_VERSION..."
    NUGET_ROOT="${NUGET_PACKAGES:-$HOME/.nuget/packages}"
    SOURCE_DIR="$NUGET_ROOT/amongus.gamelibs.steam/$GAME_LIBS_VERSION/build"
    if [ ! -d "$SOURCE_DIR" ]; then
        echo "error: AmongUs.GameLibs.Steam build folder not found: $SOURCE_DIR" >&2
        exit 1
    fi
    rm -rf "$LIBS_DIR"
    GEN_DIR="$LIBS_DIR/generated-interop"
    TOOLS_DIR="$LIBS_DIR/tools"
    mkdir -p "$CORE_DIR" "$INTEROP_DIR" "$GEN_DIR" "$TOOLS_DIR"

    dotnet tool update il2cppinterop.cli --tool-path "$TOOLS_DIR" --version 1.5.1 --add-source https://nuget.bepinex.dev/v3/index.json
    "$TOOLS_DIR/il2cppinterop" generate --input "$SOURCE_DIR" --output "$GEN_DIR" --unity "$SOURCE_DIR" --no-xref-cache
    cp "$GEN_DIR"/*.dll "$INTEROP_DIR/"
    rm -rf "$GEN_DIR" "$TOOLS_DIR"

    copy_pkg_dll() {
        pkg="$1"
        filter="$2"
        path_pat="${3:-}"
        if [ -n "$path_pat" ]; then
            found=$(find "$NUGET_ROOT/$pkg" -type f -name "$filter" | grep "$path_pat" | sort -r | head -n 1 || true)
        else
            found=$(find "$NUGET_ROOT/$pkg" -type f -name "$filter" | sort -r | head -n 1 || true)
        fi
        if [ -z "$found" ]; then
            echo "error: $filter not found under $NUGET_ROOT/$pkg" >&2
            exit 1
        fi
        cp "$found" "$CORE_DIR/"
    }

    copy_pkg_dll "harmonyx" "0Harmony.dll" "netstandard2.0"
    copy_pkg_dll "bepinex.core" "BepInEx.Core.dll" "netstandard2.0"
    copy_pkg_dll "bepinex.unity.il2cpp" "BepInEx.Unity.IL2CPP.dll" ""
    copy_pkg_dll "il2cppinterop.runtime" "Il2CppInterop.Runtime.dll" ""
    copy_pkg_dll "il2cppinterop.common" "Il2CppInterop.Common.dll" ""

    printf '%s' "$GAME_LIBS_VERSION" > "$STAMP_FILE"
fi

env -u AmongUs AmongUsBuild="$LIBS_DIR" dotnet build "$SLN" --configuration "$CONFIG" --no-restore --nologo -v minimal

BUILT_DLL="$SUBMODULE_DIR/bin/$CONFIG/net6.0/LobbyUtils.dll"
if [ ! -s "$BUILT_DLL" ]; then
    echo "error: built LobbyUtils.dll not found or empty: $BUILT_DLL" >&2
    exit 1
fi

mkdir -p "$(dirname -- "$OUT_PATH")"
cp "$BUILT_DLL" "$OUT_PATH"
SIZE=$(wc -c < "$OUT_PATH" | tr -d ' ')
SHA=$(sha256sum "$OUT_PATH" | awk '{print $1}')
echo "Bundled LobbyUtils.dll written: $OUT_PATH ($SIZE bytes, sha256=$SHA)"
