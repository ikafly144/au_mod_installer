#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
    echo "usage: $0 <path-to-pe-binary>" >&2
    exit 2
fi

bin_path="$1"
if [ ! -f "$bin_path" ]; then
    echo "error: file not found: $bin_path" >&2
    exit 2
fi

if command -v x86_64-w64-mingw32-objdump >/dev/null 2>&1; then
    objdump_bin="x86_64-w64-mingw32-objdump"
elif command -v objdump >/dev/null 2>&1; then
    objdump_bin="objdump"
else
    echo "error: objdump not found (expected x86_64-w64-mingw32-objdump or objdump)" >&2
    exit 2
fi

objdump_out="$("$objdump_bin" -p "$bin_path")"
dlls="$(printf '%s\n' "$objdump_out" | sed -n 's/^[[:space:]]*DLL Name:[[:space:]]*//p')"
if [ -z "$dlls" ]; then
    echo "error: no DLL imports found in $bin_path" >&2
    exit 1
fi

echo "=== Imported DLLs in $bin_path ==="
printf '%s\n' "$dlls"

forbidden="$(printf '%s\n' "$dlls" | grep -iE '(^|[/\\])(libgcc|libstdc\+\+|libwinpthread)' || true)"
if [ -n "$forbidden" ]; then
    echo "FAIL: forbidden MinGW runtime DLL imports detected:" >&2
    printf '%s\n' "$forbidden" >&2
    exit 1
fi

echo "OK: no libgcc / libstdc++ / libwinpthread DLL dependencies detected."
