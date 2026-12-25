#!/bin/bash
set -euo pipefail

# fetch_update.sh - Manage mod updates based on GitHub repository rules via the HTTPS Admin API

COMMAND=""
TARGET_RULE=""
API_URL="${MUS_API_URL:-}"
API_TOKEN="${MUS_API_TOKEN:-}"
API_TOKEN_FILE="${MUS_API_TOKEN_FILE:-}"
DRY_RUN=false
VERBOSE=false
BUILD=true
INTERACTIVE=false
BUILD_SOURCE="module"
BUILD_VERSION="latest"

usage() {
    echo "Usage: $0 [command] [options]"
    echo ""
    echo "Commands:"
    echo "  check      Check for available updates without applying them"
    echo "  update     Update mods to the latest version (default)"
    echo "  list       List configured rules"
    echo ""
    echo "Options:"
    echo "  --rule <file>           Target a specific rule file"
    echo "  --api-url <url>         Admin API base URL (or set MUS_API_URL)"
    echo "  --token <token>         Admin API PAT (or set MUS_API_TOKEN)"
    echo "  --token-file <path>     Path to Admin API PAT file ('-' for stdin; or set MUS_API_TOKEN_FILE)"
    echo "  --dry-run               Show what would happen without making changes"
    echo "  --no-build              Skip building tools (if already built)"
    echo "  --build-source <source> Set build source: 'local' or 'module' (default: module)"
    echo "  --build-version <ver>   Set build version for module source (default: latest)"
    echo "  --interactive           Enable interactive selection of releases"
    echo "  --verbose               Enable verbose output"
    echo "  --help                  Show this help message"
    exit 1
}

log() {
    echo "[$(date +'%Y-%m-%d %H:%M:%S')] $*"
}

debug() {
    if [ "$VERBOSE" = true ]; then
        log "DEBUG: $*"
    fi
}

while [[ $# -gt 0 ]]; do
    case $1 in
        check)
            COMMAND="check"
            shift
            ;;
        update)
            COMMAND="update"
            shift
            ;;
        list)
            COMMAND="list"
            shift
            ;;
        --rule)
            TARGET_RULE="$2"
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
        --dry-run)
            DRY_RUN=true
            shift
            ;;
        --no-build)
            BUILD=false
            shift
            ;;
        --build-source)
            BUILD_SOURCE="$2"
            shift 2
            ;;
        --build-version)
            BUILD_VERSION="$2"
            shift 2
            ;;
        --interactive)
            INTERACTIVE=true
            shift
            ;;
        --verbose)
            VERBOSE=true
            shift
            ;;
        --help|-h)
            usage
            ;;
        *)
            if [[ "$1" == -* ]]; then
                echo "Unknown option: $1"
                usage
            else
                COMMAND="$1"
                shift
            fi
            ;;
    esac
done

if [ -z "$COMMAND" ]; then
    COMMAND="update"
fi

if [ "$COMMAND" != "list" ] && [ "$DRY_RUN" = false ]; then
    if [ -z "$API_URL" ] || { [ -z "$API_TOKEN" ] && [ -z "$API_TOKEN_FILE" ]; }; then
        echo "Error: MUS_API_URL and MUS_API_TOKEN (or MUS_API_TOKEN_FILE) are required for '$COMMAND' (unless --dry-run is used)."
        echo "Set MUS_API_URL / MUS_API_TOKEN / MUS_API_TOKEN_FILE environment variables or use --api-url / --token / --token-file."
        exit 1
    fi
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

cd "$(dirname "$0")/.." || exit 1

if ! command -v jq &> /dev/null; then
    echo "Error: jq is required but not installed."
    exit 1
fi

MUS_MGR_BIN="./bin/mus-mgr"
FETCH_GH_RELEASE_BIN="./bin/fetch-gh-release"

if [ "$BUILD" = true ] && [ "$COMMAND" != "list" ]; then
    log "Building tools (Source: $BUILD_SOURCE)..."
    mkdir -p bin

    if [ "$BUILD_SOURCE" = "module" ]; then
        # shellcheck disable=SC2155
        export GOBIN="$(pwd)/bin"
        go install "github.com/ikafly144/au_mod_installer/v2/cmd/fetch-gh-release@$BUILD_VERSION"
        go install "github.com/ikafly144/au_mod_installer/v2/cmd/mus-mgr@$BUILD_VERSION"
    else
        go build -o bin/fetch-gh-release ./cmd/fetch-gh-release
        go build -o bin/mus-mgr ./cmd/mus-mgr
    fi
elif [ "$COMMAND" != "list" ]; then
    if command -v mus-mgr &> /dev/null; then
        MUS_MGR_BIN="$(command -v mus-mgr)"
    elif [ ! -x "$MUS_MGR_BIN" ]; then
        echo "Error: mus-mgr binary not found in PATH or ./bin/mus-mgr"
        exit 1
    fi
    if command -v fetch-gh-release &> /dev/null; then
        FETCH_GH_RELEASE_BIN="$(command -v fetch-gh-release)"
    elif [ ! -x "$FETCH_GH_RELEASE_BIN" ]; then
        echo "Error: fetch-gh-release binary not found in PATH or ./bin/fetch-gh-release"
        exit 1
    fi
fi

process_rule() {
    local rule_file="$1"
    local mode="$2" # check or update

    if [ ! -f "$rule_file" ]; then
        log "Warning: Rule file '$rule_file' not found."
        return 1
    fi

    log "Processing $rule_file..."

    local target_tag=""
    if [ "$INTERACTIVE" = true ]; then
        log "Fetching available releases..."
        local releases_json
        if ! releases_json=$("$FETCH_GH_RELEASE_BIN" -rule "$rule_file" -list); then
            log "Error: Failed to fetch releases list"
            return 1
        fi

        local tags=()
        local names=()
        while IFS= read -r line; do
            tags+=("$line")
        done < <(echo "$releases_json" | jq -r '.[].tag_name')

        while IFS= read -r line; do
            names+=("$line")
        done < <(echo "$releases_json" | jq -r '.[].name')

        if [ ${#tags[@]} -eq 0 ]; then
            log "No releases found."
            return 0
        fi

        echo "Available Releases:"
        for i in "${!tags[@]}"; do
            echo "$((i+1)). ${tags[$i]} (${names[$i]})"
        done

        read -r -p "Select release (default: 1): " selection
        selection=${selection:-1}

        if [[ "$selection" =~ ^[0-9]+$ ]] && [ "$selection" -ge 1 ] && [ "$selection" -le "${#tags[@]}" ]; then
            target_tag="${tags[$((selection-1))]}"
            log "Selected release: $target_tag"
        else
            log "Invalid selection, using latest: ${tags[0]}"
            target_tag="${tags[0]}"
        fi
    fi

    debug "Fetching release info for $rule_file (tag: ${target_tag:-latest})..."
    local output
    local fetch_args=(-rule "$rule_file")
    if [ -n "$target_tag" ]; then
        fetch_args+=(-tag "$target_tag")
    fi

    if ! output=$("$FETCH_GH_RELEASE_BIN" "${fetch_args[@]}"); then
        log "Error: Failed to fetch release info for $rule_file"
        return 1
    fi

    if [ -z "$output" ]; then
        log "Error: No output from fetch-gh-release"
        return 1
    fi

    local mod_id
    local version_id
    mod_id=$(echo "$output" | jq -r '.mod_id')
    version_id=$(echo "$output" | jq -r '.version_id')

    if [ "$mod_id" = "null" ] || [ -z "$mod_id" ]; then
        log "Error: Invalid mod_id in output for $rule_file"
        return 1
    fi

    debug "Latest version for $mod_id is $version_id"

    local version_exists=false
    if [ -n "$API_URL" ] && { [ -n "$API_TOKEN" ] || [ -n "$API_TOKEN_FILE" ]; }; then
        local versions_out
        if ! versions_out=$("$MUS_MGR_BIN" version list "$mod_id"); then
            log "Error: Failed to list existing versions for $mod_id via Admin API"
            return 1
        fi
        if grep -Fxq "$version_id" <<< "$versions_out"; then
            version_exists=true
        elif grep -Fxq "$version_id (yanked)" <<< "$versions_out"; then
            log "  $mod_id: Version $version_id is already registered (yanked); skipping."
            return 0
        fi
    fi

    if [ "$version_exists" = true ]; then
        log "  $mod_id: Version $version_id is already registered."
        return 0
    fi
    log "  $mod_id: New version available: $version_id"

    if [ "$mode" = "check" ] || [ "$DRY_RUN" = true ]; then
        log "  [Dry Run] Would register version $version_id"
        return 0
    fi

    log "  Registering version $version_id..."
    local args=("--mod-id" "$mod_id" "--version-id" "$version_id" "--set-latest")

    local item
    while IFS= read -r item; do
        if [ -n "$item" ] && [ "$item" != "null" ]; then
            args+=("--file" "$item")
        fi
    done < <(echo "$output" | jq -r '.files[]? // empty')

    while IFS= read -r item; do
        if [ -n "$item" ] && [ "$item" != "null" ]; then
            args+=("--dependency" "$item")
        fi
    done < <(echo "$output" | jq -r '.dependencies[]? // empty')

    while IFS= read -r item; do
        if [ -n "$item" ] && [ "$item" != "null" ]; then
            args+=("--feature" "$item")
        fi
    done < <(echo "$output" | jq -r '.features[]? // empty')

    if "$MUS_MGR_BIN" version add "${args[@]}"; then
        log "  Successfully registered $mod_id version $version_id"
        return 0
    fi
    log "  Error: Failed to register version $version_id for $mod_id"
    return 1
}

list_rules() {
    echo "Configured Rules:"
    echo "-----------------"
    printf "%-30s %-20s %s\n" "Rule File" "Mod ID" "GitHub Repo"

    for rule_file in rules/*.rule.json; do
        if [ -f "$rule_file" ]; then
            local mod_id
            local repo
            mod_id=$(jq -r '.mod_id // "unknown"' "$rule_file")
            repo=$(jq -r '.github_repo // "unknown"' "$rule_file")
            printf "%-30s %-20s %s\n" "$(basename "$rule_file")" "$mod_id" "$repo"
        fi
    done
}

case $COMMAND in
    list)
        list_rules
        ;;
    check|update)
        if [ -n "$TARGET_RULE" ]; then
            process_rule "$TARGET_RULE" "$COMMAND"
        else
            if [ "$INTERACTIVE" = true ]; then
                rules=(rules/*.rule.json)
                if [ ${#rules[@]} -eq 0 ] || [ ! -e "${rules[0]}" ]; then
                    echo "No rules found in rules/ directory."
                    exit 1
                fi

                echo "Available Rules:"
                for i in "${!rules[@]}"; do
                    mod_id=$(jq -r '.mod_id // "unknown"' "${rules[$i]}")
                    filename=$(basename "${rules[$i]}")
                    echo "$((i+1)). $filename ($mod_id)"
                done

                read -r -p "Select rule (0 for all): " selection
                if [ "$selection" = "0" ]; then
                    for rule_file in "${rules[@]}"; do
                        process_rule "$rule_file" "$COMMAND"
                        echo "----------------------------------------"
                    done
                elif [[ "$selection" =~ ^[0-9]+$ ]] && [ "$selection" -ge 1 ] && [ "$selection" -le "${#rules[@]}" ]; then
                    process_rule "${rules[$((selection-1))]}" "$COMMAND"
                else
                    echo "Invalid selection."
                    exit 1
                fi
            else
                failed=0
                for rule_file in rules/*.rule.json; do
                    if [ -f "$rule_file" ]; then
                        if ! process_rule "$rule_file" "$COMMAND"; then
                            failed=1
                        fi
                        echo "----------------------------------------"
                    fi
                done
                if [ "$failed" -ne 0 ]; then
                    log "One or more rules failed to process."
                    exit 1
                fi
            fi
        fi
        ;;
    *)
        usage
        ;;
esac

log "Operation completed."
