#!/usr/bin/env bash
# Build the CPU+GPU split benchmarks for the PS5 consoles (run on the OMEN).
#
#   bench/cpugpu/build.sh <llama-fork-checkout> <out-dir>
#
# Uses the fork's own pinned Vulkan build image and packages
# (.github/potluck/toolchain.env), so the binaries match the consoles'
# Ubuntu 26.04. Two ggml builds:
#   prod  the production Vulkan flags (GGML_NATIVE=OFF, so no AVX2 in the CPU backend)
#   zen2  the same plus AVX/AVX2/FMA/F16C/BMI2 (what a CPU-expert split would ship)
# Each gets test-backend-ops and moe_bench; membw and vk_roundtrip are built once.
# APT=live installs the same packages unpinned from the live archive (when the
# snapshot service is down).
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
src=$(cd "${1:?llama checkout}" && pwd)
out=${2:?out dir}
mkdir -p "$out"
out=$(cd "$out" && pwd)
# shellcheck source=/dev/null
. "$src/.github/potluck/toolchain.env"
docker run --rm \
  -v "$src:/src:ro" -v "$here:/bench:ro" -v "$out:/out" \
  -e JOBS="${JOBS:-16}" -e SNAP="$VULKAN_APT_SNAPSHOT" -e PKGS="$VULKAN_PACKAGES" -e FLAGS="$VULKAN_CMAKE_FLAGS" \
  -e APT="${APT:-snapshot}" -e HUID="$(id -u)" -e HGID="$(id -g)" \
  "$VULKAN_IMAGE" bash /bench/build-in-container.sh
