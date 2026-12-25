#!/bin/bash
set -euo pipefail

# register_mod.sh - Register a new mod from a rule file using mus-mgr via the HTTPS Admin API

API_URL="${MUS_API_URL:-}"
API_TOKEN="${MUS_API_TOKEN:-}"
API_TOKEN_FILE="${MUS_API_TOKEN_FILE:-}"
RULE_FILE=""
MOD_NAME=""
MOD_AUTHOR=""
MOD_DESC=""
MOD_THUMBNAIL=""
BUILD=true
BUILD_SOURCE="module"
BUILD_VERSION="latest"
DRY_RUN=false

usage() {
    echo "Usage: $0 --rule <rule_file> [options]"
    echo ""
    echo "Options:"
    echo "  --rule <file>           Path to rule file (required)"
    echo "  --name <name>           Mod name"
    echo "  --author <name>         Mod author"
    echo "  --desc <text>           Mod description"
    echo "  --thumbnail <url>       Mod thumbnail URL (https)"
    echo "  --api-url <url>         Admin API base URL (or set MUS_API_URL)"
    echo "  --token <token>         Admin API PAT (or set MUS_API_TOKEN)"
    echo "  --token-file <path>     Path to Admin API PAT file ('-' for stdin; or set MUS_API_TOKEN_FILE)"
    echo "  --dry-run               Print command without executing"
    echo "  --no-build              Skip building mus-mgr (prefer PATH, fallback ./bin/mus-mgr)"
    echo "  --build-source <source> Set build source: 'local' or 'module' (default: module)"
    echo "  --build-version <ver>   Set build version for module source (default: latest)"
    echo "  --help                  Show this help message"
    exit 0
}

while [[ $# -gt 0 ]]; do
    case $1 in
        --rule)
            RULE_FILE="$2"
            shift 2
            ;;
        --name)
            MOD_NAME="$2"
            shift 2
            ;;
        --author)
            MOD_AUTHOR="$2"
            shift 2
            ;;
        --desc)
            MOD_DESC="$2"
            shift 2
            ;;
        --thumbnail)
            MOD_THUMBNAIL="$2"
            shift 2
            ;;
        --api-url)
            API_URL="$2"
            shift 2
            ;;
        --token)
            API_TOKEN="$2"
            shift 2
            ;;
        --token-file)
            API_TOKEN_FILE="$2"
            shift 2
            ;;
        --no-build)
            BUILD=false
            shift 1
            ;;
        --build-source)
            BUILD_SOURCE="$2"
            shift 2
            ;;
        --build-version)
            BUILD_VERSION="$2"
            shift 2
            ;;
        --dry-run)
            DRY_RUN=true
            shift 1
            ;;
        --help|-h)
            usage
            ;;
        *)
            echo "Unknown option: $1"
            usage
            ;;
    esac
done

if [ -z "$RULE_FILE" ]; then
    echo "Error: Rule file is required."
    usage
fi

if [ ! -f "$RULE_FILE" ]; then
    echo "Error: Rule file '$RULE_FILE' not found."
    exit 1
fi

if ! command -v jq &> /dev/null; then
    echo "Error: jq is required."
    exit 1
fi

if [ "$DRY_RUN" = false ] && { [ -z "$API_URL" ] || { [ -z "$API_TOKEN" ] && [ -z "$API_TOKEN_FILE" ]; }; }; then
    echo "Error: MUS_API_URL and MUS_API_TOKEN (or MUS_API_TOKEN_FILE) are required (unless --dry-run is used)."
    exit 1
fi

cd "$(dirname "$0")/.." || exit 1

MUS_MGR_BIN="./bin/mus-mgr"
if [ "$BUILD" = false ]; then
    if command -v mus-mgr &> /dev/null; then
        MUS_MGR_BIN="$(command -v mus-mgr)"
    elif [ ! -x "$MUS_MGR_BIN" ]; then
        echo "Error: mus-mgr binary not found in PATH or ./bin/mus-mgr"
        exit 1
    fi
elif [ ! -f "bin/mus-mgr" ]; then
    echo "Building mus-mgr (Source: $BUILD_SOURCE)..."
    mkdir -p bin

    if [ "$BUILD_SOURCE" = "module" ]; then
        # shellcheck disable=SC2155
        export GOBIN="$(pwd)/bin"
        go install "github.com/ikafly144/au_mod_installer/v2/cmd/mus-mgr@$BUILD_VERSION"
    else
        go build -o bin/mus-mgr ./cmd/mus-mgr
    fi
fi

MOD_ID=$(jq -r '.mod_id // empty' "$RULE_FILE")

if [ -z "$MOD_ID" ]; then
    echo "Error: Could not extract mod_id from $RULE_FILE"
    exit 1
fi

echo "Registering Mod ID: $MOD_ID"

if [ -z "$MOD_THUMBNAIL" ]; then
    MOD_THUMBNAIL=$(jq -r '.thumbnail_url // empty' "$RULE_FILE")
fi

if [ -z "$MOD_NAME" ]; then
    read -r -p "Enter Mod Name [$MOD_ID]: " input
    MOD_NAME="${input:-$MOD_ID}"
fi

if [ -z "$MOD_AUTHOR" ]; then
    GH_REPO=$(jq -r '.github_repo // empty' "$RULE_FILE")
    DEFAULT_AUTHOR=""
    if [ -n "$GH_REPO" ]; then
        DEFAULT_AUTHOR=$(echo "$GH_REPO" | cut -d'/' -f1)
    fi

    prompt="Enter Mod Author"
    if [ -n "$DEFAULT_AUTHOR" ]; then
        prompt="$prompt [$DEFAULT_AUTHOR]"
    fi
    read -r -p "$prompt: " input
    MOD_AUTHOR="${input:-$DEFAULT_AUTHOR}"
fi

if [ -z "$MOD_DESC" ]; then
    read -r -p "Enter Mod Description (optional): " input
    MOD_DESC="$input"
fi

if [ -z "$MOD_AUTHOR" ]; then
    echo "Error: Author is required."
    exit 1
fi

if [ -n "$API_URL" ]; then
    export MUS_API_URL="$API_URL"
fi
if [ -n "$API_TOKEN" ]; then
    export MUS_API_TOKEN="$API_TOKEN"
fi
if [ -n "$API_TOKEN_FILE" ]; then
    export MUS_API_TOKEN_FILE="$API_TOKEN_FILE"
fi

CMD=("$MUS_MGR_BIN" mod add --id "$MOD_ID" --name "$MOD_NAME" --author "$MOD_AUTHOR")

if [ -n "$MOD_DESC" ]; then
    CMD+=(--desc "$MOD_DESC")
fi

if [ -n "$MOD_THUMBNAIL" ]; then
    CMD+=(--thumbnail-url "$MOD_THUMBNAIL")
fi

echo "Executing: ${CMD[*]}"

if [ "$DRY_RUN" = true ]; then
    exit 0
fi

"${CMD[@]}"
