#!/usr/bin/env bash
# Runs inside the fork's Vulkan build image; see build.sh.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq --no-install-recommends ca-certificates >/dev/null
if [ "$APT" = snapshot ]; then
  apt-get update -qq --snapshot "$SNAP"
  # shellcheck disable=SC2086
  apt-get install -y -qq --no-install-recommends --snapshot "$SNAP" $PKGS >/dev/null
else
  # shellcheck disable=SC2086
  apt-get install -y -qq --no-install-recommends $(echo $PKGS | sed -E 's/=[^ ]+//g') >/dev/null
fi
git config --global --add safe.directory /src
read -r -a flags <<<"$FLAGS"

glslc -mfmt=c /bench/rt.comp -o /tmp/rt.spv.h
mkdir -p /out/bin
gcc -O2 -pthread -I/tmp /bench/vk_roundtrip.c -lvulkan -o /out/bin/vk_roundtrip
gcc -O2 -mavx2 -pthread /bench/membw.c -o /out/bin/membw

build() { # name extra-flags...
  local name=$1; shift
  cmake -S /src -B "/build-$name" -G Ninja "${flags[@]}" -DLLAMA_BUILD_TESTS=ON "$@" >/dev/null
  cmake --build "/build-$name" --target test-backend-ops -j "$JOBS" >/dev/null
  mkdir -p "/out/$name"
  install -m 0755 "/build-$name/bin/test-backend-ops" "/out/$name/test-backend-ops"
  g++ -O2 -std=c++17 -I/src/ggml/include /bench/moe_bench.cpp \
    -Wl,--start-group $(find "/build-$name/ggml" -name 'lib*.a') -Wl,--end-group \
    -lvulkan -fopenmp -lpthread -ldl -o "/out/$name/moe_bench"
  grep -E '^GGML_(AVX|AVX2|FMA|F16C|BMI2|SSE42|NATIVE|OPENMP)[:=]' "/build-$name/CMakeCache.txt" > "/out/$name/cpu-flags.txt" || true
}
build prod
# (a separate AVX2 build was identical to prod: the production flags already enable AVX2)

git -C /src log -1 --format='llama %H %s' > /out/SOURCE
gcc --version | head -1 >> /out/SOURCE
echo "apt=$APT" >> /out/SOURCE
chown -R "$HUID:$HGID" /out
ls -la /out/bin /out/prod
