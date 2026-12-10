// membw: CPU streaming-read bandwidth load generator for the PS5 CPU+GPU split study.
//
//   membw <threads> <seconds> [MiB-per-thread=128]
//
// Each thread reads its own buffer (much larger than the caches) over and over
// with 256-bit loads and prints nothing until the end; the main thread prints
// one line per second ("t=<s> GB/s=<x>") and a total at the end, so the
// bandwidth during an overlapping GPU run can be read off the timestamps.
#define _GNU_SOURCE
#include <immintrin.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

static atomic_int stop_flag;
static size_t per_thread_bytes;

typedef struct {
    _Alignas(64) atomic_uint_fast64_t bytes;
    char pad[56];
} counter_t;

static counter_t *counters;

static double now_s(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return ts.tv_sec + ts.tv_nsec * 1e-9;
}

static void *worker(void *arg) {
    int id = (int)(intptr_t)arg;
    uint8_t *buf = aligned_alloc(4096, per_thread_bytes);
    if (!buf) { perror("alloc"); exit(1); }
    memset(buf, id + 1, per_thread_bytes);
    __m256i acc = _mm256_setzero_si256();
    const size_t chunk = 1 << 20; // count progress every MiB
    while (!atomic_load_explicit(&stop_flag, memory_order_relaxed)) {
        for (size_t off = 0; off < per_thread_bytes && !atomic_load_explicit(&stop_flag, memory_order_relaxed); off += chunk) {
            const __m256i *p = (const __m256i *)(buf + off);
            for (size_t i = 0; i < chunk / 32; i += 4) {
                acc = _mm256_add_epi64(acc, _mm256_load_si256(p + i));
                acc = _mm256_add_epi64(acc, _mm256_load_si256(p + i + 1));
                acc = _mm256_add_epi64(acc, _mm256_load_si256(p + i + 2));
                acc = _mm256_add_epi64(acc, _mm256_load_si256(p + i + 3));
            }
            atomic_fetch_add_explicit(&counters[id].bytes, chunk, memory_order_relaxed);
        }
    }
    volatile int64_t sink = _mm256_extract_epi64(acc, 0);
    (void)sink;
    free(buf);
    return NULL;
}

int main(int argc, char **argv) {
    if (argc < 3) {
        fprintf(stderr, "usage: %s <threads> <seconds> [MiB-per-thread=128]\n", argv[0]);
        return 2;
    }
    int nt = atoi(argv[1]);
    double secs = atof(argv[2]);
    per_thread_bytes = (size_t)(argc > 3 ? atoi(argv[3]) : 128) << 20;
    counters = aligned_alloc(64, sizeof(counter_t) * nt);
    memset(counters, 0, sizeof(counter_t) * nt);
    pthread_t th[64];
    for (int i = 0; i < nt; i++) pthread_create(&th[i], NULL, worker, (void *)(intptr_t)i);
    // let the buffers fill (memset) before measuring
    struct timespec warm = {0, 300 * 1000 * 1000};
    nanosleep(&warm, NULL);
    uint64_t last = 0;
    for (int i = 0; i < nt; i++) last += atomic_load(&counters[i].bytes);
    double t0 = now_s(), tl = t0;
    uint64_t first = last;
    while (now_s() - t0 < secs) {
        struct timespec ts = {1, 0};
        nanosleep(&ts, NULL);
        uint64_t cur = 0;
        for (int i = 0; i < nt; i++) cur += atomic_load(&counters[i].bytes);
        double t = now_s();
        struct timespec wall;
        clock_gettime(CLOCK_REALTIME, &wall);
        printf("wall=%ld.%03ld t=%.1f GB/s=%.2f\n", (long)wall.tv_sec, wall.tv_nsec / 1000000, t - t0, (cur - last) / (t - tl) / 1e9);
        fflush(stdout);
        last = cur;
        tl = t;
    }
    atomic_store(&stop_flag, 1);
    for (int i = 0; i < nt; i++) pthread_join(th[i], NULL);
    printf("total threads=%d seconds=%.1f GB/s=%.2f\n", nt, tl - t0, (last - first) / (tl - t0) / 1e9);
    return 0;
}
