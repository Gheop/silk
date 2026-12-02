#!/usr/bin/env bash
# Compares silk against svgo on the benchmark corpus: output size and
# wall-clock time per file. Requires svgo (a local binary, or npx) and the
# corpus checkout.
#
# Usage: scripts/bench.sh [corpus-dir]
#
# svgo is taken from $SVGO if set, else from PATH, else run through npx.
# npx resolves the package on every call, which adds about a second per
# file and inflates svgo's timings; prefer a local binary.
#
# SILK_FLAGS passes extra flags to silk, e.g. SILK_FLAGS="-loose-rounding
# -remove-editor-only" for the optional passes.
#
# With SILK_CHART=DIR, the script also redraws the README speed chart into
# DIR (speed-light.svg, speed-dark.svg): scripts/speedchart times five
# corpus files with hyperfine and prints the image's alt text.
set -u
export LC_ALL=C

corpus="${1:-${SILK_CORPUS:-}}"
if [ -z "$corpus" ] || [ ! -d "$corpus" ]; then
  echo "usage: scripts/bench.sh <corpus-dir>  (or set SILK_CORPUS)" >&2
  exit 2
fi
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

go build -o "$tmp/silk" ./cmd/silk || exit 1
read -r -a silk_flags <<< "${SILK_FLAGS:-}"

if [ -n "${SILK_CHART:-}" ] && ! command -v hyperfine >/dev/null 2>&1; then
  echo "SILK_CHART needs hyperfine on PATH" >&2
  exit 2
fi

if [ -n "${SVGO:-}" ]; then
  svgo_cmd=("$SVGO")
elif command -v svgo >/dev/null 2>&1; then
  svgo_cmd=(svgo)
else
  svgo_cmd=(npx svgo)
fi
echo "svgo: ${svgo_cmd[*]} ($("${svgo_cmd[@]}" --version 2>/dev/null || echo 'version unknown'))" >&2

printf '%-55s %9s %9s %7s %9s %7s %8s %8s\n' \
  FILE INPUT SILK SILK% SVGO SVGO% SILK_MS SVGO_MS

declare -a ratios_silk ratios_svgo
total_in=0 total_silk=0 total_svgo=0

while IFS= read -r f; do
  base="$(basename "$f")"
  in_size=$(stat -c%s "$f")

  t0=$(date +%s%N)
  if ! "$tmp/silk" "${silk_flags[@]}" "$f" > "$tmp/out_silk.svg"; then
    echo "silk failed on $base" >&2
    continue
  fi
  t1=$(date +%s%N)
  silk_ms=$(( (t1 - t0) / 1000000 ))
  silk_size=$(stat -c%s "$tmp/out_silk.svg")

  rm -f "$tmp/out_svgo.svg"
  t0=$(date +%s%N)
  "${svgo_cmd[@]}" --quiet -i "$f" -o "$tmp/out_svgo.svg" 2>/dev/null
  t1=$(date +%s%N)
  svgo_ms=$(( (t1 - t0) / 1000000 ))
  # A failed svgo run keeps the input size: no output means no reduction.
  svgo_size=$(stat -c%s "$tmp/out_svgo.svg" 2>/dev/null || echo "$in_size")

  silk_pct=$(awk "BEGIN{printf \"%.1f\", 100*$silk_size/$in_size}")
  svgo_pct=$(awk "BEGIN{printf \"%.1f\", 100*$svgo_size/$in_size}")
  ratios_silk+=("$silk_pct")
  ratios_svgo+=("$svgo_pct")
  total_in=$((total_in + in_size))
  total_silk=$((total_silk + silk_size))
  total_svgo=$((total_svgo + svgo_size))

  printf '%-55s %9d %9d %6s%% %9d %6s%% %8d %8d\n' \
    "${base:0:55}" "$in_size" "$silk_size" "$silk_pct" "$svgo_size" "$svgo_pct" "$silk_ms" "$svgo_ms"
done < <(find "$corpus" -name '*.svg' | sort)

median() {
  printf '%s\n' "$@" | sort -n | awk '{a[NR]=$1} END{print (NR%2? a[(NR+1)/2] : (a[NR/2]+a[NR/2+1])/2)}'
}

echo
printf 'TOTAL bytes: input=%d silk=%d (%.1f%%) svgo=%d (%.1f%%)\n' \
  "$total_in" "$total_silk" "$(awk "BEGIN{print 100*$total_silk/$total_in}")" \
  "$total_svgo" "$(awk "BEGIN{print 100*$total_svgo/$total_in}")"
printf 'MEDIAN size ratio: silk=%s%% svgo=%s%%\n' \
  "$(median "${ratios_silk[@]}")" "$(median "${ratios_svgo[@]}")"

if [ -n "${SILK_CHART:-}" ]; then
  echo
  echo "Speed chart in $SILK_CHART, alt text:"
  go run ./scripts/speedchart -silk "$tmp/silk" -svgo "${svgo_cmd[*]}" \
    -out "$SILK_CHART" "$corpus" || exit 1
fi
