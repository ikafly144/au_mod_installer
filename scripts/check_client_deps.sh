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

forbidden="$(printf '%s\n' "$dlls" | grep -iE '(^|[/\\])(libgcc|libstdc\+\+|libwinpthread|opengl32)' || true)"
if [ -n "$forbidden" ]; then
    echo "FAIL: forbidden MinGW or OpenGL DLL imports detected:" >&2
    printf '%s\n' "$forbidden" >&2
    exit 1
fi

for req in d2d1.dll dcomp.dll dwrite.dll; do
    if ! printf '%s\n' "$dlls" | grep -iqE "(^|[/\\\\])${req}$"; then
        echo "FAIL: required Win32/D2D DLL import missing: $req" >&2
        exit 1
    fi
done

echo "OK: OS-standard D2D/DComp/DWrite DLLs present; no MinGW runtime or OPENGL32.dll dependencies detected."
