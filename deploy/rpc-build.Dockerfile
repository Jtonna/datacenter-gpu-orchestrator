# llama-server-rpc image: the base of the scheduler image (deploy/Dockerfile).
#
# Builds the llama.cpp `llama-server` binary from the Potluck llama.cpp fork
# (https://github.com/Jtonna/llama.cpp-for-datacenter-gpu-orchestrator) and
# installs it as `llama-server-rpc`.
#
# Pinned fork commit: db83191c464620aed2b464bf838f928da4ecfa02 (potluck-llama-v0.4.4 candidate),
# the llama build of release 0.1.12 from its sixth programs refresh (v0.4.3 plus
# --checkpoint-near-min-step, context checkpoints kept on the devices, a second
# round of fused Vulkan ops and fit-params scratch estimates;
# no RPC change; upstream f7c9e791e). It must
# equal builds.llama in the served release.json: the scheduler checks its own
# llama-server against it at start (agent contract 5.1). Pass LLAMA_COMMIT to build
# another commit.
#
# -DLLAMA_USE_PREBUILT_UI=OFF: the scheduler does not use llama.cpp's web UI, and the
# download of the prebuilt UI fails the build when the commit does not match "latest".
#
# It also builds `llama-fit-params` from the same tree and installs it under
# that name, for defaults.node_memory_projection (the scheduler runs it with
# --fit off --fit-print on before a split model's first load). A llama.cpp
# commit without that target still builds: the image then has no
# llama-fit-params, GET /api/system says the tool is not available, and the
# scheduler plans every load with its estimate, as with the setting off.
#
# The stock pre-fork variant is kept as `rpc-build.Dockerfile.stock` for rollback.
#
# BASE_IMAGE is required (no default): the image the binary is added to, one
# with the CUDA 13 runtime and the stock llama-server.
#   docker build -f deploy/rpc-build.Dockerfile --build-arg BASE_IMAGE=<image> -t <tag> .
ARG BASE_IMAGE
# The base image is a required build argument: this small stage fails the
# build at once, with what to pass, when it is missing.
FROM nvidia/cuda:13.3.1-devel-ubuntu24.04 AS base-image-check
ARG BASE_IMAGE
RUN if [ -z "$BASE_IMAGE" ]; then echo "BASE_IMAGE is required: pass --build-arg BASE_IMAGE=<image>, an image that has llama-server (see README.md, Build the scheduler image)." >&2; exit 1; fi \
    && touch /base-image-ok

FROM nvidia/cuda:13.3.1-devel-ubuntu24.04 AS build
ARG LLAMA_REMOTE=https://github.com/Jtonna/llama.cpp-for-datacenter-gpu-orchestrator.git
ARG LLAMA_COMMIT=db83191c464620aed2b464bf838f928da4ecfa02
ARG JOBS=12
RUN apt-get update && apt-get install -y --no-install-recommends git cmake ninja-build g++ ca-certificates \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
RUN git init . && git remote add origin ${LLAMA_REMOTE} \
    && git fetch --depth 1 origin ${LLAMA_COMMIT} && git checkout FETCH_HEAD \
    && test "$(git rev-parse HEAD)" = "${LLAMA_COMMIT}"
RUN cmake -S . -B build -G Ninja -DCMAKE_BUILD_TYPE=Release \
      -DLLAMA_USE_PREBUILT_UI=OFF -DGGML_RPC=ON -DGGML_CUDA=ON -DLLAMA_CURL=OFF -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF -DLLAMA_BUILD_SERVER=ON \
      -DBUILD_SHARED_LIBS=OFF -DGGML_NATIVE=OFF -DGGML_AVX2=ON -DGGML_FMA=ON -DGGML_F16C=ON -DCMAKE_CUDA_ARCHITECTURES=120 \
      -DCMAKE_EXE_LINKER_FLAGS=-Wl,-rpath-link=/usr/local/cuda/lib64/stubs \
      -DCMAKE_LIBRARY_PATH=/usr/local/cuda/lib64/stubs \
    && cmake --build build --target llama-server -j ${JOBS}
# llama-fit-params when this commit has it (see the header); the binaries the
# final stage takes are gathered in /out under their installed names.
RUN (cmake --build build --target llama-fit-params -j ${JOBS}       || echo "llama-fit-params is not a target of this llama.cpp commit; node_memory_projection will report the tool missing" >&2)     && mkdir -p /out && cp build/bin/llama-server /out/llama-server-rpc     && if [ -x build/bin/llama-fit-params ]; then cp build/bin/llama-fit-params /out/llama-fit-params; fi

FROM ${BASE_IMAGE:-scratch}
COPY --from=base-image-check /base-image-ok /tmp/.base-image-ok
COPY --from=build /out/ /usr/local/bin/
# Resolve .local names through the host avahi socket (mounted at /run/avahi-daemon).
RUN apt-get update \
    && apt-get install -y --no-install-recommends libnss-mdns \
    && rm -rf /var/lib/apt/lists/* \
    && sed -i "s/^hosts:.*/hosts: files mdns4_minimal [NOTFOUND=return] dns/" /etc/nsswitch.conf \
    && grep -q mdns4_minimal /etc/nsswitch.conf
