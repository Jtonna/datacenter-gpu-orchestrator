// vk_roundtrip: GPU -> CPU -> GPU handoff latency on one Vulkan queue.
//
//   vk_roundtrip [iterations=5000] [floats=2048]
//
// Prints the device's memory heaps and types, then for every host-visible
// memory type runs a loop where each iteration is one full round trip:
//   CPU writes the vector (from the previous GPU result) into a mapped buffer,
//   vkQueueSubmit of a pre-recorded dispatch (b = a + 1),
//   wait for the fence (two variants: vkWaitForFences, or spinning on
//   vkGetFenceStatus), CPU reads the whole result and checks it.
// Reports median, p90, p99 and max per round trip in microseconds.
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <vulkan/vulkan.h>
#include <pthread.h>

// --- CPU read bandwidth from a mapping (pure read, 64-bit sums) -------------
typedef struct { const uint64_t *p; size_t n; uint64_t sum; } rd_t;
static void *rd_worker(void *a) {
    rd_t *r = a; uint64_t s0 = 0, s1 = 0, s2 = 0, s3 = 0;
    for (size_t i = 0; i + 3 < r->n; i += 4) { s0 += r->p[i]; s1 += r->p[i+1]; s2 += r->p[i+2]; s3 += r->p[i+3]; }
    r->sum = s0 + s1 + s2 + s3; return NULL;
}
static double now_s2(void) { struct timespec ts; clock_gettime(CLOCK_MONOTONIC, &ts); return ts.tv_sec + ts.tv_nsec * 1e-9; }
// returns GB/s reading `bytes` from p with nt threads (best of reps; stops early when slow)
static double read_bw(const void *p, size_t bytes, int nt) {
    double best = 0;
    for (int rep = 0; rep < 3; rep++) {
        pthread_t th[16]; rd_t r[16];
        size_t per = bytes / nt / 8;
        double t0 = now_s2();
        for (int i = 0; i < nt; i++) { r[i].p = (const uint64_t *)p + per * i; r[i].n = per; pthread_create(&th[i], NULL, rd_worker, &r[i]); }
        for (int i = 0; i < nt; i++) pthread_join(th[i], NULL);
        double dt = now_s2() - t0;
        double g = bytes / dt / 1e9;
        if (g > best) best = g;
        if (dt > 2.0) break;
    }
    return best;
}

static const uint32_t spv[] =
#include "rt.spv.h"
;

#define CK(x) do { VkResult r_ = (x); if (r_ != VK_SUCCESS) { fprintf(stderr, "%s:%d %s -> %d\n", __FILE__, __LINE__, #x, r_); exit(1); } } while (0)

static double now_us(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return ts.tv_sec * 1e6 + ts.tv_nsec * 1e-3;
}

static int cmpd(const void *a, const void *b) {
    double x = *(const double *)a, y = *(const double *)b;
    return x < y ? -1 : x > y;
}

static void flags_str(VkMemoryPropertyFlags f, char *out) {
    out[0] = 0;
    if (f & VK_MEMORY_PROPERTY_DEVICE_LOCAL_BIT) strcat(out, "DEVICE_LOCAL ");
    if (f & VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT) strcat(out, "HOST_VISIBLE ");
    if (f & VK_MEMORY_PROPERTY_HOST_COHERENT_BIT) strcat(out, "HOST_COHERENT ");
    if (f & VK_MEMORY_PROPERTY_HOST_CACHED_BIT) strcat(out, "HOST_CACHED ");
    if (f & VK_MEMORY_PROPERTY_LAZILY_ALLOCATED_BIT) strcat(out, "LAZY ");
    if (f & 0x40) strcat(out, "DEVICE_COHERENT_AMD ");
    if (f & 0x80) strcat(out, "DEVICE_UNCACHED_AMD ");
}

int main(int argc, char **argv) {
    int iters = argc > 1 ? atoi(argv[1]) : 5000;
    uint32_t n = argc > 2 ? (uint32_t)atoi(argv[2]) : 2048;
    size_t bytes = n * sizeof(float);

    VkApplicationInfo app = {VK_STRUCTURE_TYPE_APPLICATION_INFO, NULL, "vk_roundtrip", 1, NULL, 0, VK_API_VERSION_1_2};
    VkInstanceCreateInfo ici = {VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO, NULL, 0, &app, 0, NULL, 0, NULL};
    VkInstance inst;
    CK(vkCreateInstance(&ici, NULL, &inst));
    uint32_t npd = 0;
    CK(vkEnumeratePhysicalDevices(inst, &npd, NULL));
    VkPhysicalDevice pds[8];
    if (npd > 8) npd = 8;
    CK(vkEnumeratePhysicalDevices(inst, &npd, pds));
    VkPhysicalDevice pd = VK_NULL_HANDLE;
    for (uint32_t i = 0; i < npd; i++) {
        VkPhysicalDeviceProperties p;
        vkGetPhysicalDeviceProperties(pds[i], &p);
        printf("device %u: %s type=%d api=%u.%u.%u\n", i, p.deviceName, p.deviceType,
               VK_API_VERSION_MAJOR(p.apiVersion), VK_API_VERSION_MINOR(p.apiVersion), VK_API_VERSION_PATCH(p.apiVersion));
        if (pd == VK_NULL_HANDLE && (p.deviceType == VK_PHYSICAL_DEVICE_TYPE_INTEGRATED_GPU || p.deviceType == VK_PHYSICAL_DEVICE_TYPE_DISCRETE_GPU)) pd = pds[i];
    }
    if (pd == VK_NULL_HANDLE) { fprintf(stderr, "no GPU\n"); return 1; }

    VkPhysicalDeviceMemoryProperties mp;
    vkGetPhysicalDeviceMemoryProperties(pd, &mp);
    for (uint32_t h = 0; h < mp.memoryHeapCount; h++)
        printf("heap %u: %.0f MiB%s\n", h, mp.memoryHeaps[h].size / 1048576.0,
               (mp.memoryHeaps[h].flags & VK_MEMORY_HEAP_DEVICE_LOCAL_BIT) ? " DEVICE_LOCAL" : "");
    for (uint32_t t = 0; t < mp.memoryTypeCount; t++) {
        char s[256];
        flags_str(mp.memoryTypes[t].propertyFlags, s);
        printf("type %u: heap %u %s\n", t, mp.memoryTypes[t].heapIndex, s);
    }

    uint32_t nqf = 0;
    vkGetPhysicalDeviceQueueFamilyProperties(pd, &nqf, NULL);
    VkQueueFamilyProperties qfp[16];
    if (nqf > 16) nqf = 16;
    vkGetPhysicalDeviceQueueFamilyProperties(pd, &nqf, qfp);
    uint32_t qf = UINT32_MAX;
    for (uint32_t i = 0; i < nqf; i++)
        if (qfp[i].queueFlags & VK_QUEUE_COMPUTE_BIT) { qf = i; break; }  // same family ggml-vulkan prefers first
    float prio = 1.0f;
    VkDeviceQueueCreateInfo qci = {VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO, NULL, 0, qf, 1, &prio};
    VkDeviceCreateInfo dci = {VK_STRUCTURE_TYPE_DEVICE_CREATE_INFO, NULL, 0, 1, &qci, 0, NULL, 0, NULL, NULL};
    VkDevice dev;
    CK(vkCreateDevice(pd, &dci, NULL, &dev));
    VkQueue q;
    vkGetDeviceQueue(dev, qf, 0, &q);
    printf("queue family %u flags=0x%x\n", qf, qfp[qf].queueFlags);

    VkShaderModuleCreateInfo smci = {VK_STRUCTURE_TYPE_SHADER_MODULE_CREATE_INFO, NULL, 0, sizeof(spv), spv};
    VkShaderModule sm;
    CK(vkCreateShaderModule(dev, &smci, NULL, &sm));
    VkDescriptorSetLayoutBinding b[2] = {
        {0, VK_DESCRIPTOR_TYPE_STORAGE_BUFFER, 1, VK_SHADER_STAGE_COMPUTE_BIT, NULL},
        {1, VK_DESCRIPTOR_TYPE_STORAGE_BUFFER, 1, VK_SHADER_STAGE_COMPUTE_BIT, NULL}};
    VkDescriptorSetLayoutCreateInfo dslci = {VK_STRUCTURE_TYPE_DESCRIPTOR_SET_LAYOUT_CREATE_INFO, NULL, 0, 2, b};
    VkDescriptorSetLayout dsl;
    CK(vkCreateDescriptorSetLayout(dev, &dslci, NULL, &dsl));
    VkPushConstantRange pcr = {VK_SHADER_STAGE_COMPUTE_BIT, 0, 4};
    VkPipelineLayoutCreateInfo plci = {VK_STRUCTURE_TYPE_PIPELINE_LAYOUT_CREATE_INFO, NULL, 0, 1, &dsl, 1, &pcr};
    VkPipelineLayout pl;
    CK(vkCreatePipelineLayout(dev, &plci, NULL, &pl));
    VkComputePipelineCreateInfo cpci = {VK_STRUCTURE_TYPE_COMPUTE_PIPELINE_CREATE_INFO, NULL, 0,
        {VK_STRUCTURE_TYPE_PIPELINE_SHADER_STAGE_CREATE_INFO, NULL, 0, VK_SHADER_STAGE_COMPUTE_BIT, sm, "main", NULL}, pl, VK_NULL_HANDLE, 0};
    VkPipeline pipe;
    CK(vkCreateComputePipelines(dev, VK_NULL_HANDLE, 1, &cpci, NULL, &pipe));
    VkCommandPoolCreateInfo cpi = {VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO, NULL, 0, qf};
    VkCommandPool cp;
    CK(vkCreateCommandPool(dev, &cpi, NULL, &cp));
    VkFenceCreateInfo fci = {VK_STRUCTURE_TYPE_FENCE_CREATE_INFO, NULL, 0};
    VkFence fence;
    CK(vkCreateFence(dev, &fci, NULL, &fence));

    double *lat = malloc(sizeof(double) * iters);
    float *host = malloc(bytes);
    float *tmp = malloc(bytes);

    {
        size_t rb = (size_t)(argc > 3 ? atoi(argv[3]) : 256) << 20;
        printf("\nCPU read bandwidth from a mapping, %zu MiB, pure read (GB/s, best of up to 3)\n", rb >> 20);
        void *h = aligned_alloc(4096, rb);
        memset(h, 1, rb);
        printf("malloc (ordinary host memory)                         1T %6.2f  6T %6.2f\n", read_bw(h, rb, 1), read_bw(h, rb, 6));
        free(h);
        for (uint32_t t = 0; t < mp.memoryTypeCount; t++) {
            VkMemoryPropertyFlags f = mp.memoryTypes[t].propertyFlags;
            if (!(f & VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT) || (f & 0xC0)) continue;
            VkMemoryAllocateInfo mai = {VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO, NULL, rb, t};
            VkDeviceMemory mem;
            if (vkAllocateMemory(dev, &mai, NULL, &mem) != VK_SUCCESS) { printf("type %u: alloc failed\n", t); continue; }
            void *m;
            CK(vkMapMemory(dev, mem, 0, rb, 0, &m));
            double t0 = now_s2();
            memset(m, 1, rb);
            double wbw = rb / (now_s2() - t0) / 1e9;
            char fs[256];
            flags_str(f, fs);
            // uncached reads can be very slow: measure 1T on 16 MiB first and only go bigger if fast
            size_t probe = rb < ((size_t)16 << 20) ? rb : ((size_t)16 << 20);
            double r1 = read_bw(m, probe, 1);
            double r6 = read_bw(m, r1 > 2.0 ? rb : probe, 6);
            printf("type %-2u %-44s 1T %6.2f  6T %6.2f   (CPU write %5.2f)\n", t, fs, r1, r6, wbw);
            fflush(stdout);
            vkUnmapMemory(dev, mem);
            vkFreeMemory(dev, mem, NULL);
        }
    }

    printf("\nround trip = CPU write %zu B -> submit -> fence -> CPU read %zu B; %d iterations after 500 warm-up\n", bytes, bytes, iters);
    printf("%-5s %-50s %-6s %9s %9s %9s %9s %9s\n", "type", "flags", "wait", "median_us", "p90_us", "p99_us", "max_us", "mean_us");

    for (uint32_t t = 0; t < mp.memoryTypeCount; t++) {
        VkMemoryPropertyFlags f = mp.memoryTypes[t].propertyFlags;
        if (!(f & VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT) || !(f & VK_MEMORY_PROPERTY_HOST_COHERENT_BIT)) continue;
        if (f & 0xC0) continue; // skip AMD device-coherent types (not what ggml uses)
        // two buffers in one allocation
        VkBuffer buf[2];
        VkBufferCreateInfo bci = {VK_STRUCTURE_TYPE_BUFFER_CREATE_INFO, NULL, 0, bytes, VK_BUFFER_USAGE_STORAGE_BUFFER_BIT, VK_SHARING_MODE_EXCLUSIVE, 0, NULL};
        CK(vkCreateBuffer(dev, &bci, NULL, &buf[0]));
        CK(vkCreateBuffer(dev, &bci, NULL, &buf[1]));
        VkMemoryRequirements mr;
        vkGetBufferMemoryRequirements(dev, buf[0], &mr);
        if (!(mr.memoryTypeBits & (1u << t))) { vkDestroyBuffer(dev, buf[0], NULL); vkDestroyBuffer(dev, buf[1], NULL); continue; }
        VkDeviceSize stride = (mr.size + mr.alignment - 1) / mr.alignment * mr.alignment;
        VkMemoryAllocateInfo mai = {VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO, NULL, stride * 2, t};
        VkDeviceMemory mem;
        if (vkAllocateMemory(dev, &mai, NULL, &mem) != VK_SUCCESS) { printf("type %u: alloc failed\n", t); continue; }
        CK(vkBindBufferMemory(dev, buf[0], mem, 0));
        CK(vkBindBufferMemory(dev, buf[1], mem, stride));
        uint8_t *map;
        CK(vkMapMemory(dev, mem, 0, stride * 2, 0, (void **)&map));
        float *in = (float *)map, *out = (float *)(map + stride);

        VkDescriptorPoolSize ps = {VK_DESCRIPTOR_TYPE_STORAGE_BUFFER, 2};
        VkDescriptorPoolCreateInfo dpci = {VK_STRUCTURE_TYPE_DESCRIPTOR_POOL_CREATE_INFO, NULL, 0, 1, 1, &ps};
        VkDescriptorPool dp;
        CK(vkCreateDescriptorPool(dev, &dpci, NULL, &dp));
        VkDescriptorSetAllocateInfo dsai = {VK_STRUCTURE_TYPE_DESCRIPTOR_SET_ALLOCATE_INFO, NULL, dp, 1, &dsl};
        VkDescriptorSet ds;
        CK(vkAllocateDescriptorSets(dev, &dsai, &ds));
        VkDescriptorBufferInfo dbi[2] = {{buf[0], 0, bytes}, {buf[1], 0, bytes}};
        VkWriteDescriptorSet w[2] = {
            {VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET, NULL, ds, 0, 0, 1, VK_DESCRIPTOR_TYPE_STORAGE_BUFFER, NULL, &dbi[0], NULL},
            {VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET, NULL, ds, 1, 0, 1, VK_DESCRIPTOR_TYPE_STORAGE_BUFFER, NULL, &dbi[1], NULL}};
        vkUpdateDescriptorSets(dev, 2, w, 0, NULL);

        VkCommandBufferAllocateInfo cbai = {VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO, NULL, cp, VK_COMMAND_BUFFER_LEVEL_PRIMARY, 1};
        VkCommandBuffer cb;
        CK(vkAllocateCommandBuffers(dev, &cbai, &cb));
        VkCommandBufferBeginInfo cbbi = {VK_STRUCTURE_TYPE_COMMAND_BUFFER_BEGIN_INFO, NULL, 0, NULL};
        CK(vkBeginCommandBuffer(cb, &cbbi));
        vkCmdBindPipeline(cb, VK_PIPELINE_BIND_POINT_COMPUTE, pipe);
        vkCmdBindDescriptorSets(cb, VK_PIPELINE_BIND_POINT_COMPUTE, pl, 0, 1, &ds, 0, NULL);
        vkCmdPushConstants(cb, pl, VK_SHADER_STAGE_COMPUTE_BIT, 0, 4, &n);
        vkCmdDispatch(cb, (n + 255) / 256, 1, 1);
        VkMemoryBarrier mb = {VK_STRUCTURE_TYPE_MEMORY_BARRIER, NULL, VK_ACCESS_SHADER_WRITE_BIT, VK_ACCESS_HOST_READ_BIT};
        vkCmdPipelineBarrier(cb, VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT, VK_PIPELINE_STAGE_HOST_BIT, 0, 1, &mb, 0, NULL, 0, NULL);
        CK(vkEndCommandBuffer(cb));
        VkSubmitInfo si = {VK_STRUCTURE_TYPE_SUBMIT_INFO, NULL, 0, NULL, NULL, 1, &cb, 0, NULL};

        for (int spin = 0; spin < 2; spin++) {
            for (uint32_t i = 0; i < n; i++) host[i] = (float)(i & 1023);
            int bad = 0;
            for (int it = -500; it < iters; it++) {
                double t0 = now_us();
                memcpy(in, host, bytes);                  // CPU -> GPU
                CK(vkQueueSubmit(q, 1, &si, fence));
                if (spin) {
                    while (vkGetFenceStatus(dev, fence) == VK_NOT_READY) { }
                } else {
                    CK(vkWaitForFences(dev, 1, &fence, VK_TRUE, UINT64_MAX));
                }
                memcpy(tmp, out, bytes);                  // GPU -> CPU
                CK(vkResetFences(dev, 1, &fence));
                double t1 = now_us();
                if (tmp[1] != host[1] + 1.0f) bad++;
                for (uint32_t i = 0; i < n; i++) host[i] = tmp[i] > 4000.0f ? 0.0f : tmp[i]; // the CPU's "work": next input
                if (it >= 0) lat[it] = t1 - t0;
            }
            qsort(lat, iters, sizeof(double), cmpd);
            double sum = 0;
            for (int i = 0; i < iters; i++) sum += lat[i];
            char s[256];
            flags_str(f, s);
            printf("%-5u %-50s %-6s %9.1f %9.1f %9.1f %9.1f %9.1f%s\n", t, s, spin ? "spin" : "wait",
                   lat[iters / 2], lat[iters * 90 / 100], lat[iters * 99 / 100], lat[iters - 1], sum / iters,
                   bad ? "  CHECK FAILED" : "");
            fflush(stdout);
        }
        vkFreeCommandBuffers(dev, cp, 1, &cb);
        vkDestroyDescriptorPool(dev, dp, NULL);
        vkUnmapMemory(dev, mem);
        vkDestroyBuffer(dev, buf[0], NULL);
        vkDestroyBuffer(dev, buf[1], NULL);
        vkFreeMemory(dev, mem, NULL);
    }
    vkDestroyFence(dev, fence, NULL);
    vkDestroyCommandPool(dev, cp, NULL);
    vkDestroyPipeline(dev, pipe, NULL);
    vkDestroyPipelineLayout(dev, pl, NULL);
    vkDestroyDescriptorSetLayout(dev, dsl, NULL);
    vkDestroyShaderModule(dev, sm, NULL);
    vkDestroyDevice(dev, NULL);
    vkDestroyInstance(inst, NULL);
    return 0;
}
