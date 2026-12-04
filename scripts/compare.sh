#!/usr/bin/env bash
# Compares silk with other SVG optimizers on a corpus: total output size,
# per-file median and wall-clock time, one process per file, each tool with
# its default settings. Tools that are not installed are skipped.
#
# Usage: scripts/compare.sh [corpus-dir]
#
# Commands come from PATH; override one with its variable, for example
# SVGO=/path/to/svgo or SVGO_LL="npx svgo-ll". A file a tool fails on
# counts at its input size: no output means no reduction.
set -u
export LC_ALL=C

corpus="${1:-${SILK_CORPUS:-}}"
if [ -z "$corpus" ] || [ ! -d "$corpus" ]; then
  echo "usage: scripts/compare.sh <corpus-dir>  (or set SILK_CORPUS)" >&2
  exit 2
fi
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
go build -o "$tmp/silk" ./cmd/silk || exit 1

# NAME|COMMAND, where the command reads $in and writes $out.
tools=(
  "silk|\"$tmp/silk\" \"\$in\" > \"\$out\""
  "svgo|${SVGO:-svgo} --quiet -i \"\$in\" -o \"\$out\""
  "svgo-ll|${SVGO_LL:-svgo-ll} --quiet -i \"\$in\" -o \"\$out\""
  "oxvg|${OXVG:-oxvg} optimise \"\$in\" -o \"\$out\""
  "svgm|${SVGM:-svgm} \"\$in\" -o \"\$out\""
  "scour|${SCOUR:-scour} -q -i \"\$in\" -o \"\$out\""
  "svgcleaner|${SVGCLEANER:-svgcleaner} \"\$in\" \"\$out\""
)

mapfile -t files < <(find "$corpus" -name '*.svg' | sort)

printf '%-11s %9s %8s %8s %7s\n' TOOL TOTAL% MEDIAN% TIME_MS FAILED
for spec in "${tools[@]}"; do
  name="${spec%%|*}"
  cmd="${spec#*|}"
  bin="${cmd%% *}"
  bin="${bin//\"/}"
  if [ "$name" != silk ] && ! command -v "$bin" >/dev/null 2>&1; then
    printf '%-11s not installed\n' "$name"
    continue
  fi
  total_in=0 total_out=0 total_ms=0 failed=0
  ratios=()
  for in in "${files[@]}"; do
    out="$tmp/out.svg"
    rm -f "$out"
    in_size=$(stat -L -c%s "$in")
    t0=$(date +%s%N)
    in="$in" out="$out" bash -c "$cmd" >/dev/null 2>&1
    t1=$(date +%s%N)
    size=$(stat -c%s "$out" 2>/dev/null || echo 0)
    if [ "$size" -eq 0 ]; then
      size=$in_size
      failed=$((failed + 1))
    fi
    total_in=$((total_in + in_size))
    total_out=$((total_out + size))
    total_ms=$((total_ms + (t1 - t0) / 1000000))
    ratios+=("$(awk "BEGIN{printf \"%.1f\", 100*$size/$in_size}")")
  done
  median=$(printf '%s\n' "${ratios[@]}" | sort -n |
    awk '{a[NR]=$1} END{print (NR%2? a[(NR+1)/2] : (a[NR/2]+a[NR/2+1])/2)}')
  printf '%-11s %8.1f%% %7s%% %8d %7d\n' "$name" \
    "$(awk "BEGIN{print 100*$total_out/$total_in}")" "$median" "$total_ms" "$failed"
done
