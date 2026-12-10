// moe_bench: decode-shaped MoE expert FFN timing with ggml, for the PS5
// CPU+GPU split study (one model's experts split between the GPU and the CPU).
//
// Shapes default to Qwen4-35B-A3B (n_embd 2048, expert ffn 512, 256 experts,
// gate/up Q4_K, down Q6_K as in the UD-Q4_K_XL file's Q4 layers).
// Each "token" runs L layers; every layer reads n_used random distinct
// experts out of 256, from one of P weight pools (P copies of a layer's
// expert tensors), so the weights come from DRAM and not from the caches.
//
// Modes
//   gpu        one graph of L layers on the GPU, n_gpu experts per layer
//   cpu        one graph of L layers on the CPU, n_cpu experts per layer
//   layers     per layer: CPU->GPU input, GPU graph (n_gpu experts) on a
//              worker thread and, if n_cpu>0, at the same time a CPU graph
//              (n_cpu experts) on this thread, then GPU->CPU output and the
//              sum on the CPU. One handoff round trip per layer.
//   matvec     plain decode mat-vec (MUL_MAT, n=1) over big Q4_K weights,
//              for bandwidth (on --backend gpu or cpu)
//
// Output: one summary line with median/mean/p90 ms per token, ms per layer
// and weight GB/s, plus the wall-clock start/end for matching overlaps.
#include "ggml.h"
#include "ggml-alloc.h"
#include "ggml-backend.h"
#include "ggml-cpu.h"

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <random>
#include <string>
#include <thread>
#include <vector>
#include <immintrin.h>

static double now_ms() {
    return std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now().time_since_epoch()).count();
}
static double wall_s() {
    return std::chrono::duration<double>(std::chrono::system_clock::now().time_since_epoch()).count();
}

struct opts {
    std::string mode = "gpu";
    std::string backend = "gpu"; // for matvec
    int n_gpu = 8, n_cpu = 0, threads = 4, layers = 13, pools = 3, n_expert = 256;
    int n_embd = 2048, n_ff = 512;
    double seconds = 10;
    ggml_type gu = GGML_TYPE_Q4_K, dn = GGML_TYPE_Q6_K;
    bool repack = false;
    bool gpu_host_weights = false;
    int tokens = 1;
    int mv_mb = 200, mv_parts = 4, mv_reps = 4;
};

static ggml_type parse_type(const char * s) {
    for (int t = 0; t < GGML_TYPE_COUNT; t++) {
        const char * n = ggml_type_name((ggml_type) t);
        if (n && strcasecmp(n, s) == 0) return (ggml_type) t;
    }
    fprintf(stderr, "unknown type %s\n", s);
    exit(2);
}

// --- weights ---------------------------------------------------------------

static std::vector<uint8_t> make_quant(ggml_type t, int64_t k, int64_t m, int64_t copies, std::mt19937 & rng) {
    std::vector<float> f(k * m);
    std::normal_distribution<float> nd(0.0f, 0.02f);
    for (auto & v : f) v = nd(rng);
    size_t one = ggml_row_size(t, k) * m;
    std::vector<uint8_t> out(one * copies);
    ggml_quantize_chunk(t, f.data(), out.data(), 0, m, k, nullptr);
    for (int64_t c = 1; c < copies; c++) memcpy(out.data() + c * one, out.data(), one);
    return out;
}

struct pool_t {
    ggml_context * ctx_a = nullptr, * ctx_b = nullptr;
    ggml_backend_buffer_t buf_a = nullptr, buf_b = nullptr;
    ggml_tensor * gate = nullptr, * up = nullptr, * down = nullptr;
};

typedef ggml_backend_buffer_type_t * (*get_extra_bufts_t)(ggml_backend_dev_t);

static ggml_backend_buffer_type_t cpu_repack_buft() {
    ggml_backend_dev_t dev = ggml_backend_dev_by_type(GGML_BACKEND_DEVICE_TYPE_CPU);
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    auto fn = (get_extra_bufts_t) ggml_backend_reg_get_proc_address(reg, "ggml_backend_dev_get_extra_bufts");
    if (!fn) return nullptr;
    for (ggml_backend_buffer_type_t * b = fn(dev); b && *b; b++) {
        if (strcmp(ggml_backend_buft_name(*b), "CPU_REPACK") == 0) return *b;
    }
    return nullptr;
}

static ggml_context * new_ctx(int n) {
    ggml_init_params p = {ggml_tensor_overhead() * n + 1024, nullptr, true};
    return ggml_init(p);
}

// gate/up in ctx_a (repack buffer when asked and the type is Q4_K), down in ctx_b.
static pool_t make_pool(const opts & o, ggml_backend_t be, bool is_cpu, const std::vector<uint8_t> & gq, const std::vector<uint8_t> & dq) {
    pool_t p;
    p.ctx_a = new_ctx(4);
    p.ctx_b = new_ctx(4);
    p.gate = ggml_new_tensor_3d(p.ctx_a, o.gu, o.n_embd, o.n_ff, o.n_expert);
    p.up   = ggml_new_tensor_3d(p.ctx_a, o.gu, o.n_embd, o.n_ff, o.n_expert);
    p.down = ggml_new_tensor_3d(p.ctx_b, o.dn, o.n_ff, o.n_embd, o.n_expert);
    ggml_backend_buffer_type_t buft_d = ggml_backend_get_default_buffer_type(be);
    if (!is_cpu && o.gpu_host_weights) {
        // the Vulkan host (pinned, host-cached) buffer type: weights the CPU could share
        buft_d = ggml_backend_dev_host_buffer_type(ggml_backend_get_device(be));
        if (!buft_d) { fprintf(stderr, "no host buffer type\n"); exit(1); }
    }
    ggml_backend_buffer_type_t buft_a = buft_d;
    if (is_cpu && o.repack && o.gu == GGML_TYPE_Q4_K) {
        auto rb = cpu_repack_buft();
        if (rb) buft_a = rb; else fprintf(stderr, "no CPU_REPACK buffer type\n");
    }
    p.buf_a = ggml_backend_alloc_ctx_tensors_from_buft(p.ctx_a, buft_a);
    p.buf_b = ggml_backend_alloc_ctx_tensors_from_buft(p.ctx_b, buft_d);
    if (!p.buf_a || !p.buf_b) { fprintf(stderr, "weight allocation failed\n"); exit(1); }
    ggml_backend_tensor_set(p.gate, gq.data(), 0, ggml_nbytes(p.gate));
    ggml_backend_tensor_set(p.up,   gq.data(), 0, ggml_nbytes(p.up));
    ggml_backend_tensor_set(p.down, dq.data(), 0, ggml_nbytes(p.down));
    return p;
}

// --- graphs ----------------------------------------------------------------

static ggml_tensor * ffn(ggml_context * ctx, const opts & o, ggml_tensor * x, const pool_t & p, ggml_tensor * ids, int n_used) {
    ggml_tensor * g = ggml_mul_mat_id(ctx, p.gate, x, ids);   // [n_ff, n_used, 1]
    ggml_tensor * u = ggml_mul_mat_id(ctx, p.up, x, ids);
    ggml_tensor * h = ggml_swiglu_split(ctx, g, u);
    ggml_tensor * d = ggml_mul_mat_id(ctx, p.down, h, ids);   // [n_embd, n_used, T]
    const int T = o.tokens;
    ggml_tensor * acc = ggml_view_2d(ctx, d, o.n_embd, T, d->nb[2], 0);
    for (int e = 1; e < n_used; e++) {
        acc = ggml_add(ctx, acc, ggml_view_2d(ctx, d, o.n_embd, T, d->nb[2], e * d->nb[1]));
    }
    if (n_used == 1) acc = ggml_cont(ctx, acc);
    return ggml_reshape_3d(ctx, acc, o.n_embd, 1, T);
}

struct graph_t {
    ggml_context * ctx = nullptr;
    ggml_cgraph * gf = nullptr;
    ggml_gallocr_t ga = nullptr;
    ggml_tensor * x = nullptr, * out = nullptr;
    std::vector<ggml_tensor *> ids;
};

// layers [l0, l1) chained in one graph
static graph_t build(const opts & o, ggml_backend_t be, const std::vector<pool_t> & pools, int l0, int l1, int n_used) {
    graph_t g;
    g.ctx = new_ctx(64 * (l1 - l0) + 64);
    g.gf = ggml_new_graph_custom(g.ctx, 64 * (l1 - l0) + 64, false);
    g.x = ggml_new_tensor_3d(g.ctx, GGML_TYPE_F32, o.n_embd, 1, o.tokens);
    ggml_set_input(g.x);
    ggml_tensor * cur = g.x;
    for (int l = l0; l < l1; l++) {
        ggml_tensor * ids = ggml_new_tensor_2d(g.ctx, GGML_TYPE_I32, n_used, o.tokens);
        ggml_set_input(ids);
        g.ids.push_back(ids);
        cur = ffn(g.ctx, o, cur, pools[l % pools.size()], ids, n_used);
    }
    g.out = cur;
    ggml_set_output(g.out);
    ggml_build_forward_expand(g.gf, g.out);
    g.ga = ggml_gallocr_new(ggml_backend_get_default_buffer_type(be));
    if (!ggml_gallocr_alloc_graph(g.ga, g.gf)) { fprintf(stderr, "graph alloc failed\n"); exit(1); }
    return g;
}

static void draw_ids(std::mt19937 & rng, int n_expert, int n, int32_t * out) {
    // n distinct experts
    for (int i = 0; i < n; i++) {
        for (;;) {
            int32_t e = (int32_t)(rng() % n_expert);
            bool dup = false;
            for (int j = 0; j < i; j++) dup |= out[j] == e;
            if (!dup) { out[i] = e; break; }
        }
    }
}

static void report(const char * label, const opts & o, std::vector<double> & t, double bytes_per_iter, int layers, double w0, double w1) {
    std::sort(t.begin(), t.end());
    double sum = 0;
    for (double v : t) sum += v;
    double mean = sum / t.size();
    printf("%s iters=%zu median_ms=%.3f mean_ms=%.3f p90_ms=%.3f min_ms=%.3f per_layer_ms=%.4f weight_MB_per_iter=%.2f GBps=%.1f wall=%.3f..%.3f\n",
           label, t.size(), t[t.size() / 2], mean, t[t.size() * 9 / 10], t[0], t[t.size() / 2] / std::max(1, layers),
           bytes_per_iter / 1e6, bytes_per_iter / (mean / 1e3) / 1e9, w0, w1);
    fflush(stdout);
}

int main(int argc, char ** argv) {
    opts o;
    for (int i = 1; i < argc; i++) {
        std::string a = argv[i];
        auto next = [&]() { if (i + 1 >= argc) { fprintf(stderr, "missing value for %s\n", a.c_str()); exit(2); } return std::string(argv[++i]); };
        if (a == "--mode") o.mode = next();
        else if (a == "--backend") o.backend = next();
        else if (a == "--n-gpu") o.n_gpu = std::stoi(next());
        else if (a == "--n-cpu") o.n_cpu = std::stoi(next());
        else if (a == "-t" || a == "--threads") o.threads = std::stoi(next());
        else if (a == "--layers") o.layers = std::stoi(next());
        else if (a == "--pools") o.pools = std::stoi(next());
        else if (a == "--seconds") o.seconds = std::stod(next());
        else if (a == "--gu") o.gu = parse_type(next().c_str());
        else if (a == "--down") o.dn = parse_type(next().c_str());
        else if (a == "--repack") o.repack = true;
        else if (a == "--gpu-host-weights") o.gpu_host_weights = true;
        else if (a == "--tokens") o.tokens = std::stoi(next());
        else if (a == "--mv-mb") o.mv_mb = std::stoi(next());
        else if (a == "--mv-parts") o.mv_parts = std::stoi(next());
        else if (a == "--mv-reps") o.mv_reps = std::stoi(next());
        else { fprintf(stderr, "unknown arg %s\n", a.c_str()); return 2; }
    }

    ggml_backend_t gpu = nullptr, cpu = nullptr;
    bool need_gpu = o.mode == "gpu" || o.mode == "layers" || (o.mode == "matvec" && o.backend == "gpu");
    bool need_cpu = o.mode == "cpu" || (o.mode == "layers" && o.n_cpu > 0) || (o.mode == "matvec" && o.backend == "cpu");
    if (need_gpu) {
        for (size_t i = 0; i < ggml_backend_dev_count(); i++) {
            ggml_backend_dev_t d = ggml_backend_dev_get(i);
            if (strncmp(ggml_backend_dev_name(d), "Vulkan", 6) == 0) { gpu = ggml_backend_dev_init(d, nullptr); break; }
        }
        if (!gpu) { fprintf(stderr, "no Vulkan device\n"); return 1; }
    }
    if (need_cpu) {
        cpu = ggml_backend_cpu_init();
        ggml_backend_cpu_set_n_threads(cpu, o.threads);
    }
    std::mt19937 rng(1234);
    const char * cpu_feat = ggml_cpu_has_avx2() ? "avx2" : (ggml_cpu_has_avx() ? "avx" : "sse");
    printf("config mode=%s backend=%s n_gpu=%d n_cpu=%d threads=%d layers=%d pools=%d gu=%s down=%s repack=%d gpu_host_weights=%d tokens=%d cpu_simd=%s\n",
           o.mode.c_str(), o.backend.c_str(), o.n_gpu, o.n_cpu, o.threads, o.layers, o.pools, ggml_type_name(o.gu), ggml_type_name(o.dn), o.repack, o.gpu_host_weights, o.tokens, cpu_feat);
    if (o.tokens > 1 && o.mode != "gpu" && o.mode != "cpu") { fprintf(stderr, "--tokens only for gpu/cpu modes\n"); return 2; }
    fflush(stdout);

    if (o.mode == "matvec") {
        ggml_backend_t be = o.backend == "gpu" ? gpu : cpu;
        const int64_t k = 2048;
        int64_t rows = (int64_t)((double) o.mv_mb * 1e6 / o.mv_parts / ggml_row_size(GGML_TYPE_Q4_K, k));
        rows -= rows % 256;
        auto q = make_quant(GGML_TYPE_Q4_K, k, 256, rows / 256, rng);
        ggml_context * wctx = new_ctx(o.mv_parts + 1);
        std::vector<ggml_tensor *> W;
        for (int i = 0; i < o.mv_parts; i++) W.push_back(ggml_new_tensor_2d(wctx, GGML_TYPE_Q4_K, k, rows));
        ggml_backend_buffer_t wb = ggml_backend_alloc_ctx_tensors(wctx, be);
        for (auto * w : W) ggml_backend_tensor_set(w, q.data(), 0, ggml_nbytes(w));
        graph_t g;
        int nn = o.mv_parts * o.mv_reps;
        g.ctx = new_ctx(4 * nn + 16);
        g.gf = ggml_new_graph_custom(g.ctx, 4 * nn + 16, false);
        g.x = ggml_new_tensor_2d(g.ctx, GGML_TYPE_F32, k, 1);
        ggml_set_input(g.x);
        for (int r = 0; r < o.mv_reps; r++)
            for (int i = 0; i < o.mv_parts; i++) {
                ggml_tensor * y = ggml_mul_mat(g.ctx, W[i], g.x);
                ggml_set_output(y);
                ggml_build_forward_expand(g.gf, y);
            }
        g.ga = ggml_gallocr_new(ggml_backend_get_default_buffer_type(be));
        ggml_gallocr_alloc_graph(g.ga, g.gf);
        std::vector<float> xv(k, 0.01f);
        ggml_backend_tensor_set(g.x, xv.data(), 0, k * 4);
        double bytes = (double) ggml_nbytes(W[0]) * nn;
        for (int w = 0; w < 3; w++) ggml_backend_graph_compute(be, g.gf);
        std::vector<double> t;
        double w0 = wall_s(), start = now_ms();
        while (now_ms() - start < o.seconds * 1e3) {
            double t0 = now_ms();
            ggml_backend_graph_compute(be, g.gf);
            t.push_back(now_ms() - t0);
        }
        char label[64];
        snprintf(label, sizeof label, "RESULT matvec-%s", o.backend.c_str());
        report(label, o, t, bytes, 0, w0, wall_s());
        (void) wb;
        return 0;
    }

    // expert weights
    auto gq = make_quant(o.gu, o.n_embd, o.n_ff, o.n_expert, rng);
    auto dq = make_quant(o.dn, o.n_ff, o.n_embd, o.n_expert, rng);
    double expert_bytes = 2.0 * ggml_row_size(o.gu, o.n_embd) * o.n_ff + (double) ggml_row_size(o.dn, o.n_ff) * o.n_embd;
    printf("expert_MB=%.3f (gate+up+down)\n", expert_bytes / 1e6);

    std::vector<pool_t> gpools, cpools;
    if (gpu) for (int i = 0; i < o.pools; i++) gpools.push_back(make_pool(o, gpu, false, gq, dq));
    if (cpu) for (int i = 0; i < o.pools; i++) cpools.push_back(make_pool(o, cpu, true, gq, dq));

    std::vector<float> xv(o.n_embd);
    for (int i = 0; i < o.n_embd; i++) xv[i] = 0.01f * ((i % 17) - 8);

    if (o.mode == "gpu" || o.mode == "cpu") {
        bool is_gpu = o.mode == "gpu";
        ggml_backend_t be = is_gpu ? gpu : cpu;
        int n_used = is_gpu ? o.n_gpu : o.n_cpu;
        graph_t g = build(o, be, is_gpu ? gpools : cpools, 0, o.layers, n_used);
        std::vector<int32_t> ids((size_t) n_used * o.tokens);
        std::vector<float> xs((size_t) o.n_embd * o.tokens);
        for (size_t i = 0; i < xs.size(); i++) xs[i] = xv[i % o.n_embd];
        auto set_inputs = [&]() {
            for (auto * t : g.ids) {
                for (int k = 0; k < o.tokens; k++) draw_ids(rng, o.n_expert, n_used, ids.data() + (size_t) k * n_used);
                ggml_backend_tensor_set(t, ids.data(), 0, ids.size() * 4);
            }
            ggml_backend_tensor_set(g.x, xs.data(), 0, xs.size() * 4);
        };
        for (int w = 0; w < 5; w++) { set_inputs(); ggml_backend_graph_compute(be, g.gf); }
        std::vector<double> t;
        std::vector<float> outv(o.n_embd);
        double w0 = wall_s(), start = now_ms();
        while (now_ms() - start < o.seconds * 1e3) {
            set_inputs();
            double t0 = now_ms();
            ggml_backend_graph_compute(be, g.gf);
            ggml_backend_tensor_get(g.out, outv.data(), 0, o.n_embd * 4);
            t.push_back(now_ms() - t0);
        }
        if (!std::isfinite(outv[0])) printf("warning: output not finite\n");
        char label[96];
        snprintf(label, sizeof label, "RESULT %s-graph n_used=%d tokens=%d", o.mode.c_str(), n_used, o.tokens);
        report(label, o, t, expert_bytes * n_used * o.layers, o.layers, w0, wall_s());
        if (o.tokens > 1) {
            double mean = 0; for (double v : t) mean += v; mean /= t.size();
            double flop = 2.0 * o.tokens * n_used * o.layers * (3.0 * o.n_embd * o.n_ff);
            printf("PREFILL expert_token_rows_per_ms=%.1f GFLOPs=%.1f (tokens*n_used*layers / mean ms)\n",
                   (double) o.tokens * n_used * o.layers / mean, flop / (mean / 1e3) / 1e9);
        }
        return 0;
    }

    if (o.mode != "layers") { fprintf(stderr, "unknown mode\n"); return 2; }

    // per-layer graphs, GPU on a worker thread, CPU on this thread
    std::vector<graph_t> gg, cg;
    for (int l = 0; l < o.layers; l++) {
        gg.push_back(build(o, gpu, gpools, l, l + 1, o.n_gpu));
        if (o.n_cpu > 0) cg.push_back(build(o, cpu, cpools, l, l + 1, o.n_cpu));
    }
    std::atomic<int> go{-1}, done{-1};
    std::atomic<bool> quit{false};
    std::thread worker([&]() {
        int last = -1;
        while (!quit.load(std::memory_order_acquire)) {
            int v = go.load(std::memory_order_acquire);
            if (v == last) { _mm_pause(); continue; }
            last = v;
            ggml_backend_graph_compute(gpu, gg[v % o.layers].gf);
            done.store(v, std::memory_order_release);
        }
    });
    std::vector<int32_t> ids(o.n_gpu + o.n_cpu);
    std::vector<float> x(xv), og(o.n_embd), oc(o.n_embd);
    int seq = 0;
    double t_set = 0, t_wait = 0, t_get = 0, t_cpu = 0;
    auto token = [&](bool timed, std::vector<double> * tl) {
        for (int l = 0; l < o.layers; l++) {
            draw_ids(rng, o.n_expert, o.n_gpu + o.n_cpu, ids.data());
            ggml_backend_tensor_set(gg[l].ids[0], ids.data(), 0, o.n_gpu * 4);
            if (o.n_cpu > 0) ggml_backend_tensor_set(cg[l].ids[0], ids.data() + o.n_gpu, 0, o.n_cpu * 4);
        }
        x = xv;
        double t0 = now_ms();
        for (int l = 0; l < o.layers; l++) {
            double a = now_ms();
            ggml_backend_tensor_set(gg[l].x, x.data(), 0, o.n_embd * 4);              // CPU -> GPU
            if (o.n_cpu > 0) ggml_backend_tensor_set(cg[l].x, x.data(), 0, o.n_embd * 4);
            double b = now_ms();
            int my = seq++;
            go.store(my, std::memory_order_release);
            if (o.n_cpu > 0) ggml_backend_graph_compute(cpu, cg[l].gf);
            double c = now_ms();
            while (done.load(std::memory_order_acquire) != my) _mm_pause();
            double d = now_ms();
            ggml_backend_tensor_get(gg[l].out, og.data(), 0, o.n_embd * 4);           // GPU -> CPU
            if (o.n_cpu > 0) ggml_backend_tensor_get(cg[l].out, oc.data(), 0, o.n_embd * 4);
            double ss = 0;
            for (int i = 0; i < o.n_embd; i++) { float v = og[i] + (o.n_cpu > 0 ? oc[i] : 0.0f); x[i] = v; ss += (double) v * v; }
            float inv = ss > 0 ? (float)(1.0 / std::sqrt(ss / o.n_embd)) * 0.05f : 1.0f;
            for (int i = 0; i < o.n_embd; i++) x[i] *= inv;
            double e = now_ms();
            if (timed) { t_set += b - a; t_cpu += c - b; t_wait += d - c; t_get += e - d; }
        }
        if (tl) tl->push_back(now_ms() - t0);
    };
    for (int w = 0; w < 5; w++) token(false, nullptr);
    std::vector<double> t;
    double w0 = wall_s(), start = now_ms();
    while (now_ms() - start < o.seconds * 1e3) token(true, &t);
    double w1 = wall_s();
    quit.store(true);
    worker.join();
    char label[96];
    snprintf(label, sizeof label, "RESULT layers n_gpu=%d n_cpu=%d", o.n_gpu, o.n_cpu);
    report(label, o, t, expert_bytes * (o.n_gpu + o.n_cpu) * o.layers, o.layers, w0, w1);
    double n = (double) t.size() * o.layers;
    printf("BREAKDOWN per layer: set_ms=%.4f cpu_compute_ms=%.4f wait_gpu_after_cpu_ms=%.4f get_and_sum_ms=%.4f\n",
           t_set / n, t_cpu / n, t_wait / n, t_get / n);
    return 0;
}
